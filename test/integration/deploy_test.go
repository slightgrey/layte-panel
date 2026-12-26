//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/sites"
	"github.com/slightgrey/layte-panel/internal/store"
)

// gitServer makes this VM a Git server, reached as git@git.layte-it.test,
// so private repositories are tested without an account anywhere.
type gitServer struct{ dir string }

func newGitServer(t *testing.T) *gitServer {
	t.Helper()
	g := &gitServer{dir: "/srv/layte-it-git"}
	if exec.Command("id", "git").Run() == nil {
		t.Skip("this VM already has a user called git")
	}
	run := func(name string, args ...string) {
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v %s", name, args, err, out)
		}
	}
	hosts, _ := os.ReadFile("/etc/hosts")
	t.Cleanup(func() {
		exec.Command("userdel", "--force", "git").Run() // an SSH session may still be closing
		os.RemoveAll(g.dir)
		os.WriteFile("/etc/hosts", hosts, 0o644)
	})
	run("useradd", "--system", "--create-home", "--home-dir", g.dir, "--shell", "/usr/bin/git-shell", "git")
	os.WriteFile("/etc/hosts", append(hosts, "\n127.0.0.1 git.layte-it.test\n"...), 0o644)
	run("runuser", "-u", "git", "--", "mkdir", "-m700", g.dir+"/.ssh", g.dir+"/work")
	g.git(t, g.dir, "init", "-q", "--bare", "-b", "main", g.dir+"/app.git")
	g.git(t, g.dir, "init", "-q", "-b", "main", g.dir+"/work")
	return g
}

func (g *gitServer) git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("runuser", append([]string{"-u", "git", "--", "/usr/bin/git", "-c", "user.name=it", "-c", "user.email=it@layte-it.test"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// push replaces the repository's content with files.
func (g *gitServer) push(t *testing.T, files map[string]string) {
	t.Helper()
	work := g.dir + "/work"
	old, _ := filepath.Glob(work + "/*")
	for _, f := range old {
		if filepath.Base(f) != ".git" {
			os.RemoveAll(f)
		}
	}
	for name, body := range files {
		exec.Command("runuser", "-u", "git", "--", "mkdir", "-p", filepath.Dir(work+"/"+name)).Run()
		writeAs(t, "git", work+"/"+name, body)
	}
	g.git(t, work, "add", "-A")
	g.git(t, work, "commit", "-q", "-m", "it")
	g.git(t, work, "push", "-q", g.dir+"/app.git", "main")
}

const itRepo = "git@git.layte-it.test:app.git"

func TestDeployNode(t *testing.T) {
	const domain = "deploy-it.test"
	e := setup(t)
	ctx := context.Background()
	g := newGitServer(t)
	site := newSite(t, e, sites.CreateRequest{Domain: domain, Kind: "node"}, "/etc/layte/deploy/"+domain, "/etc/layte/deploy/"+domain+".pub")
	dir := "/home/" + site.SystemUser + "/" + domain
	source := func(f sites.SourceFields) {
		t.Helper()
		if err := e.svc.SetSource(ctx, site, f); err != nil {
			t.Fatal(err)
		}
		site = mustSite(t, e, site.ID)
	}
	deploy := func() {
		t.Helper()
		job, err := e.svc.Deploy(ctx, e.actor, site)
		e.job(t, job, err)
		site = mustSite(t, e, site.ID)
	}
	deployFails := func(want ...string) {
		t.Helper()
		job, err := e.svc.Deploy(ctx, e.actor, site)
		msg := e.failed(t, job, err)
		for _, w := range want {
			if !strings.Contains(msg, w) {
				t.Errorf("no %q in: %s", w, msg)
			}
		}
	}

	// A public repository over https.
	source(sites.SourceFields{Repo: "https://github.com/heroku/nodejs-getting-started"})
	deploy()
	eventually(t, domain, "/", "Node.js")
	if len(site.App.Current.Commit) != 40 {
		t.Errorf("commit: %+v", site.App.Current)
	}
	if st, _ := e.svc.AppStatus(ctx, e.actor, site); !st.Exposed {
		t.Error("that app listens on every address: the panel should say so")
	}
	source(sites.SourceFields{Repo: "https://github.com/heroku/no-such-repository-layte"})
	deployFails("isn't public")

	// A private one: refused until the site's key is allowed in.
	files := func(text, setup string) map[string]string {
		return map[string]string{
			"apps/web/package.json": `{"name":"it","private":true,"packageManager":"yarn@4.9.1","scripts":{"build":"node -e \"fs.writeFileSync('built.txt', process.env.BUILD_WORD || 'none')\"","start":"node index.js","migrate":"` + setup + `"},"dependencies":{"express":"^5.0.0"}}`,
			"apps/web/index.js":     strings.Replace(expressApp, `"express-it pid="`, `"`+text+` " + read("built.txt") + " " + read("../../../../data/n.txt") + " pid="`, 1),
		}
	}
	const migrate = `node -e \"fs.mkdirSync('../../../../data',{recursive:true});fs.writeFileSync('../../../../data/n.txt','migrated')\"`
	g.push(t, files("private-one", migrate))
	source(sites.SourceFields{Repo: itRepo, Branch: "main", Subdir: "apps/web", Setup: "migrate"})
	deployFails("deploy key; create it")
	key, err := e.svc.DeployKey(ctx, e.actor, site)
	if err != nil {
		t.Fatal(err)
	}
	deployFails("doesn't accept this site's deploy key")
	eventually(t, domain, "/", "Node.js") // still the first one
	writeAs(t, "git", g.dir+"/.ssh/authorized_keys", key+"\n")
	exec.Command("chmod", "600", g.dir+"/.ssh/authorized_keys").Run()
	job, err := e.svc.SetAppVars(ctx, e.actor, site, map[string]string{"BUILD_WORD": "word-1"}, nil)
	e.job(t, job, err)
	deploy()
	eventually(t, domain, "/", "private-one word-1 migrated")
	first := site.App.Current
	if look := getPath(t, domain, "/look"); strings.Contains(look, `"uid":0`) || !strings.Contains(look, `"root":[]`) {
		t.Errorf("sandbox: %s", look)
	}
	if out, _ := exec.Command("find", dir+"/releases", "-name", ".git").Output(); len(out) != 0 {
		t.Errorf("history left: %s", out)
	}
	if out, _ := exec.Command("find", dir, "-user", "root", "-not", "-path", dir+"/logs/*").Output(); len(out) != 0 {
		t.Errorf("owned by root:\n%s", out)
	}
	if out, _ := exec.Command("runuser", "-u", site.SystemUser, "--", "cat", "/etc/layte/deploy/"+domain).Output(); len(out) != 0 {
		t.Error("the site's user can read the private key")
	}

	// Versions that don't build, or don't start: the live one stays.
	broken := files("never", migrate)
	broken["apps/web/package.json"] = strings.Replace(broken["apps/web/package.json"], `node -e \"fs.writeFileSync('built.txt'`, `node -e \"console.log('it-build-broke');process.exit(4);(''`, 1)
	g.push(t, broken)
	deployFails("the build failed", "it-build-broke")
	eventually(t, domain, "/", "private-one")
	crash := files("never", migrate)
	crash["apps/web/index.js"] = `throw new Error("it-crash")`
	g.push(t, crash)
	deployFails("previous version again", "it-crash")
	eventually(t, domain, "/", "private-one word-1")
	if site = mustSite(t, e, site.ID); site.App.Current != first {
		t.Errorf("after failed deploys: %+v, want %+v", site.App.Current, first)
	}

	// The next good one, back, and forth.
	g.push(t, files("private-two", migrate))
	deploy()
	eventually(t, domain, "/", "private-two")
	for _, want := range []string{"private-one", "private-two"} {
		job, err = e.svc.RollBack(ctx, e.actor, site)
		e.job(t, job, err)
		eventually(t, domain, "/", want)
		site = mustSite(t, e, site.ID)
	}
	if kept, _ := filepath.Glob(dir + "/releases/*"); len(kept) != 2 {
		t.Errorf("versions kept: %v", kept)
	}
	if _, err := os.Stat(dir + "/tmp/npm"); err == nil {
		t.Error("the packages' download cache was left")
	}
	nginxTestOK(t)
}

func TestDeployStatic(t *testing.T) {
	const domain = "sdeploy-it.test"
	e := setup(t)
	ctx := context.Background()
	g := newGitServer(t)
	site := newSite(t, e, sites.CreateRequest{Domain: domain, Kind: "static"}, "/etc/layte/deploy/"+domain)
	deploy := func(f sites.SourceFields) {
		t.Helper()
		if err := e.svc.SetSource(ctx, site, f); err != nil {
			t.Fatal(err)
		}
		site = mustSite(t, e, site.ID)
		job, err := e.svc.Deploy(ctx, e.actor, site)
		e.job(t, job, err)
		site = mustSite(t, e, site.ID)
	}
	deploy(sites.SourceFields{Repo: "https://github.com/mdn/beginner-html-site-styled"})
	eventually(t, domain, "/", "Mozilla is cool")
	if st := status(t, domain, "/styles/style.css"); st != "200" {
		t.Errorf("stylesheet: %s", st)
	}

	// React with Vite, installed by pnpm.
	key, err := e.svc.DeployKey(ctx, e.actor, site)
	if err != nil {
		t.Fatal(err)
	}
	writeAs(t, "git", g.dir+"/.ssh/authorized_keys", key+"\n")
	exec.Command("chmod", "600", g.dir+"/.ssh/authorized_keys").Run()
	job, err := e.svc.SetAppVars(ctx, e.actor, site, map[string]string{"VITE_WORD": "word-from-panel"}, nil)
	e.job(t, job, err)
	g.push(t, map[string]string{
		"package.json": `{"name":"v","private":true,"type":"module","packageManager":"pnpm@10.34.10","scripts":{"build":"vite build"},"dependencies":{"react":"^19.0.0","react-dom":"^19.0.0"},"devDependencies":{"vite":"^7.0.0"}}`,
		"index.html":   `<title>vite-it</title><div id="root"></div><script type="module" src="/main.js"></script>`,
		"main.js":      `import { createElement } from "react"; import { createRoot } from "react-dom/client"; createRoot(document.getElementById("root")).render(createElement("h1", null, import.meta.env.VITE_WORD));`,
	})
	deploy(sites.SourceFields{Repo: itRepo})
	body := eventually(t, domain, "/", "vite-it")
	_, rest, _ := strings.Cut(body, `src="`)
	asset, _, _ := strings.Cut(rest, `"`)
	if js := getPath(t, domain, asset); !strings.Contains(js, "word-from-panel") {
		t.Errorf("%s lacks the variable: %.100s", asset, js)
	}
	if deep := getPath(t, domain, "/some/page"); !strings.Contains(deep, "vite-it") {
		t.Errorf("deep link: %.200s", deep)
	}
	if left, _ := filepath.Glob("/home/" + site.SystemUser + "/" + domain + "/releases/*"); len(left) != 1 {
		t.Errorf("left after a static deploy: %v", left)
	}

	// A link to another site's file isn't followed by nginx.
	other := newSite(t, e, sites.CreateRequest{Domain: "victim-it.test", Kind: "static"})
	pub := "/home/" + site.SystemUser + "/" + domain + "/public"
	if out, err := exec.Command("runuser", "-u", site.SystemUser, "--", "ln", "-s", "/home/"+other.SystemUser+"/victim-it.test/public/index.html", pub+"/x.txt").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	eventually(t, "victim-it.test", "/", "victim-it.test is ready")
	if body := getPath(t, domain, "/x.txt"); strings.Contains(body, "victim-it") || !strings.Contains(body, "vite-it") {
		t.Errorf("a link into another site shows its file: %.300s", body)
	}

	job, err = e.svc.RollBack(ctx, e.actor, site)
	e.job(t, job, err)
	eventually(t, domain, "/", "Mozilla is cool")
	if site = mustSite(t, e, site.ID); site.App.Previous == (store.Deployed{}) {
		t.Error("the newer version is forgotten")
	}

	// More RAM than there is: said clearly, and the site stays.
	g.push(t, map[string]string{
		"package.json": `{"name":"big","private":true,"scripts":{"build":"node -e \"const a=[];for(;;)a.push(Buffer.alloc(2e7,1))\""}}`,
	})
	if err := e.svc.SetSource(ctx, site, sites.SourceFields{Repo: itRepo}); err != nil {
		t.Fatal(err)
	}
	job, err = e.svc.Deploy(ctx, e.actor, mustSite(t, e, site.ID))
	if msg := e.failed(t, job, err); !strings.Contains(msg, "more RAM than the server can spare") || !strings.Contains(msg, "upload the result") {
		t.Errorf("out of RAM: %s", msg)
	}
	eventually(t, domain, "/", "Mozilla is cool")
	nginxTestOK(t)
}

package actions

import (
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
)

func TestValidateSource(t *testing.T) {
	for _, ok := range []string{
		"https://github.com/you/project.git", "https://github.com/you/project", "https://git.example.co.uk/a/b/c.git",
		"git@github.com:you/project.git", "git@gitlab.com:group/sub/project",
	} {
		if err := ValidateRepo(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "ext::sh -c id", "file:///etc", "/etc", "-oProxyCommand=id", "--upload-pack=id", "http://github.com/a/b", "ssh://git@github.com/a/b",
		"git://github.com/a/b", "https://", "https://github.com", "https://-x.com/a", "https://user:pw@github.com/a/b", "https://github.com/a b",
		"https://github.com/../b", "https://github.com/a?x=1", "https://github.com/a#x", "https://127.0.0.1/a", "https://github.com:22/a",
		"git@github.com:-oProxyCommand=id", "git@-oProxyCommand=id:a/b", "git@github.com:a/b\n", "git@github.com:a/b;id", "git@github.com", "git@github.com:/../b", "GIT@github.com:a/b",
	} {
		if err := ValidateRepo(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	const repo = "https://github.com/a/b"
	for name, s := range map[string][4]string{
		"branch option": {"-x"}, "branch dots": {"a..b"}, "branch space": {"a b"},
		"subdir up": {"", "../x"}, "subdir abs": {"", "/etc"}, "subdir .git": {"", ".git"}, "subdir systemd %h": {"", "%h"}, "subdir option": {"", "-x"}, "subdir newline": {"", "a\nUser=root"},
		"output up": {"", "", "dist/../../x"}, "output dot": {"", "", "."}, "setup shell": {"", "", "", "a;b"}, "setup option": {"", "", "", "--x"},
	} {
		if err := ValidateSource(repo, s[0], s[1], s[2], s[3]); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := ValidateSource(repo, "feat/x-1", "apps/web", ".output/public", "setup:prod"); err != nil {
		t.Error(err)
	}
	for _, bad := range []string{"app", "releases/previous", "releases/2026", "releases/20261226113000/", "releases/20261226113000/../x", "releases/20261226113000/a b"} {
		if err := validReleaseDir(bad); err == nil {
			t.Errorf("version %q accepted", bad)
		}
	}
}

func TestDeployKey(t *testing.T) {
	d := devDeps(t)
	p := newAppSite(t, d).AppRef
	out, err := d.deployKey(ctx, agent.Actor{}, p)
	if err != nil {
		t.Fatal(err)
	}
	pub := out.(map[string]string)["public_key"]
	private, _ := d.FS.ReadFile("/etc/layte/deploy/app.test")
	signer, err := ssh.ParsePrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))); pub != want+" layte-app.test" || !strings.HasPrefix(pub, "ssh-ed25519 ") {
		t.Errorf("public key %q, want %q", pub, want)
	}
	if again, _ := d.deployKey(ctx, agent.Actor{}, p); again.(map[string]string)["public_key"] != pub {
		t.Error("the key changed")
	}
	if _, err := d.appRemove(ctx, agent.Actor{}, p); err != nil {
		t.Fatal(err)
	}
	if d.publicDeployKey("app.test") != "" {
		t.Error("the key outlives the site")
	}
}

func deployFiles(t *testing.T, d Deps, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		full := "/home/apptest/app.test/" + dir + "/" + name
		if err := d.FS.MkdirAll(full[:strings.LastIndex(full, "/")], 0o755); err != nil {
			t.Fatal(err)
		}
		if err := d.FS.WriteFileAtomic(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDeployFetch(t *testing.T) {
	d := devDeps(t)
	p := newAppSite(t, d)
	d.FS.MkdirAll("/usr/bin", 0o755)
	d.FS.WriteFileAtomic(gitBin, nil, 0o755)
	fr := d.Runner.(*system.FakeRunner)
	fetch := func(repo string) (AppResult, string) {
		t.Helper()
		out, err := d.deployFetch(ctx, agent.Actor{}, DeployFetchParams{AppRef: p.AppRef, Repo: repo, Branch: "main", Release: "20261226113000"})
		if err != nil {
			t.Fatal(err)
		}
		calls := fr.CallList()
		return out.(AppResult), calls[len(calls)-1]
	}
	res, call := fetch("https://github.com/a/b.git")
	if !res.OK || len(res.Commit) != 40 {
		t.Errorf("%+v", res)
	}
	for _, want := range []string{"--unit=layte-git-app.test.service", "--property=User=apptest", "--setenv=GIT_ALLOW_PROTOCOL=https:ssh", "--setenv=GIT_TERMINAL_PROMPT=0",
		" /usr/bin/git clone --depth=1 --single-branch --no-tags --branch=main -- https://github.com/a/b.git /home/apptest/app.test/releases/20261226113000"} {
		if !strings.Contains(call, want) {
			t.Errorf("lacks %s: %s", want, call)
		}
	}
	if strings.Contains(call, "LoadCredential") || strings.Contains(call, "EnvironmentFile") {
		t.Errorf("git gets the key or the variables: %s", call)
	}
	if res, _ := fetch("git@github.com:a/b.git"); res.OK || !strings.Contains(res.Reason, "deploy key") {
		t.Errorf("without a key: %+v", res)
	}
	d.deployKey(ctx, agent.Actor{}, p.AppRef)
	if _, call := fetch("git@github.com:a/b.git"); !strings.Contains(call, "--property=LoadCredential=deploy-key:/etc/layte/deploy/app.test ") || !strings.Contains(call, "-i /run/credentials/layte-git-app.test.service/deploy-key ") {
		t.Errorf("with a key: %s", call)
	}
}

func TestFindPackageManager(t *testing.T) {
	const dir, npx = "releases/20261226113000", "/lib/node_modules/npm/bin/npx-cli.js --yes "
	for name, tt := range map[string]struct {
		files    map[string]string
		sub      string
		contains string
		not      string
	}{
		"npm without a lockfile": {files: map[string]string{"package.json": `{}`}, contains: "npm-cli.js install --no-audit"},
		"npm":                    {files: map[string]string{"package.json": `{}`, "package-lock.json": "{}"}, contains: "npm-cli.js ci --no-audit"},
		"pnpm":                   {files: map[string]string{"package.json": `{}`, "pnpm-lock.yaml": ""}, contains: npx + "pnpm@10 install", not: "npm-cli"},
		"pnpm, pinned":           {files: map[string]string{"package.json": `{"packageManager":"pnpm@9.1.2+sha512.abc"}`, "pnpm-lock.yaml": ""}, contains: npx + "pnpm@9.1.2 install"},
		"pnpm monorepo":          {files: map[string]string{"package.json": `{"packageManager":"pnpm@9.1.2"}`, "pnpm-lock.yaml": "", "apps/web/package.json": `{}`}, sub: "/apps/web", contains: "pnpm@9.1.2 install"},
		"yarn 1":                 {files: map[string]string{"package.json": `{}`, "yarn.lock": "# yarn lockfile v1"}, contains: npx + "yarn@1.22.22 install --non-interactive --frozen-lockfile"},
		"yarn 4":                 {files: map[string]string{"package.json": `{}`, "yarn.lock": "__metadata:\n  version: 8"}, contains: npx + "@yarnpkg/cli-dist@4 install --immutable"},
		"a trick version":        {files: map[string]string{"package.json": `{"packageManager":"pnpm@file:../x"}`}, contains: "npm-cli.js install", not: "pnpm"},
	} {
		t.Run(name, func(t *testing.T) {
			d := devDeps(t)
			p := newAppSite(t, d)
			deployFiles(t, d, dir, tt.files)
			b := build{site: p.site(), dir: dir + tt.sub, node: "24.24.0"}
			pm := d.findPackageManager(ctx, b, d.readPackage(ctx, b.site, b.dir))
			got := strings.Join(append(pm.run, pm.install...), " ")
			if !strings.Contains(got, tt.contains) || tt.not != "" && strings.Contains(got, tt.not) {
				t.Errorf("got %s", got)
			}
		})
	}
}

func TestDeployBuildStatic(t *testing.T) {
	const dir = "releases/20261226113000"
	const src = `{"scripts":{"build":"x"}}`
	for name, tt := range map[string]struct {
		files          map[string]string
		output         string
		folder, reason string
	}{
		"Vite: not its source page": {files: map[string]string{"package.json": src, "index.html": "src"}, folder: dir + "/dist"}, // the fake build writes dist/
		"output set":                {files: map[string]string{"package.json": src, "www/index.html": "x"}, output: "www", folder: dir + "/www"},
		"wrong output":              {files: map[string]string{"package.json": src}, output: "www", reason: "no index.html in www"},
		"Angular, committed":        {files: map[string]string{"dist/my-app/browser/index.html": "x"}, folder: dir + "/dist/my-app/browser"},
		"plain HTML":                {files: map[string]string{"index.html": "x", "dist/index.html": "y"}, folder: dir},
		"nothing":                   {files: map[string]string{"README.md": "x"}, reason: "set the build folder"},
	} {
		t.Run(name, func(t *testing.T) {
			d := devDeps(t)
			p := newAppSite(t, d)
			deployFiles(t, d, dir, tt.files)
			deployFiles(t, d, dir, map[string]string{".git/HEAD": "x"})
			out, err := d.deployBuild(ctx, agent.Actor{}, DeployBuildParams{AppRef: p.AppRef, Static: true, Node: "24", Dir: dir, Output: tt.output})
			if err != nil {
				t.Fatal(err)
			}
			res := out.(AppResult)
			if res.Folder != tt.folder || !strings.Contains(res.Reason, tt.reason) || res.OK != (tt.reason == "") {
				t.Errorf("%+v", res)
			}
			if ok, _ := d.FS.Exists("/home/apptest/app.test/" + dir + "/.git"); ok {
				t.Error("the history would be served")
			}
		})
	}
}

func TestDeployStatic(t *testing.T) {
	d := devDeps(t)
	p := newAppSite(t, d).AppRef
	live := func() string {
		b, _ := d.FS.ReadFile("/home/apptest/app.test/public/index.html")
		return string(b)
	}
	do := func(op, folder string) error {
		_, err := d.deployStatic(ctx, agent.Actor{}, DeployStaticParams{AppRef: p, Op: op, Folder: folder})
		return err
	}
	if err := do("rollback", ""); err == nil {
		t.Error("rolled back to nothing")
	}
	const one, two = "releases/20261226113000/dist", "releases/20261226113001"
	deployFiles(t, d, one, map[string]string{"index.html": "one"})
	deployFiles(t, d, two, map[string]string{"index.html": "two"})
	if err := do("publish", "releases/20261226113009"); err == nil || !strings.Contains(live(), "is ready") {
		t.Errorf("published nothing: %v, live %q", err, live())
	}
	for _, step := range []struct{ op, folder, want string }{{"publish", one, "one"}, {"publish", two, "two"}, {"rollback", "", "one"}, {"rollback", "", "two"}} {
		if err := do(step.op, step.folder); err != nil || live() != step.want {
			t.Errorf("%s %s: %v, live %q", step.op, step.folder, err, live())
		}
	}
	if out, err := d.deployClean(ctx, agent.Actor{}, DeployCleanParams{AppRef: p}); err != nil || out.(map[string]int)["deleted"] != 1 {
		t.Errorf("clean: %v %v", out, err)
	}
	if err := do("rollback", ""); err != nil || live() != "one" {
		t.Errorf("clean-up took the previous version: %v", err)
	}
}

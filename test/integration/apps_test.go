//go:build integration

package integration

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/sites"
	"github.com/slightgrey/layte-panel/internal/store"
)

func ptr[T any](v T) *T { return &v }

// newSite creates a site that is deleted, with its files, after the test.
func newSite(t *testing.T, e *env, req sites.CreateRequest, leftovers ...string) store.Site {
	t.Helper()
	ctx := context.Background()
	before := foreignChecksums(t)
	jobID, id, err := e.svc.Create(ctx, e.actor, req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		site, err := e.st.SiteByID(ctx, id)
		if err != nil {
			return // the test deleted it (or creating it failed)
		}
		job, err := e.svc.Delete(ctx, e.actor, site, sites.DeleteRequest{ConfirmDomain: req.Domain, RemoveFiles: true, DropDB: true})
		if err != nil {
			t.Fatal(err)
		}
		e.wait(t, job)
		for _, p := range append(leftovers, "/home/"+site.SystemUser+"/"+req.Domain, "/etc/nginx/sites-enabled/layte-"+req.Domain+".conf",
			"/etc/systemd/system/layte-app-"+req.Domain+".service", "/etc/layte/node/"+req.Domain+".env", "/etc/logrotate.d/layte-app-"+req.Domain) {
			if _, err := os.Lstat(p); err == nil {
				t.Errorf("%s left behind", p)
			}
		}
		for f, sum := range foreignChecksums(t) {
			if before[f] != sum {
				t.Errorf("%s changed", f)
			}
		}
	})
	e.wait(t, jobID)
	nginxTestOK(t)
	return mustSite(t, e, id)
}

func mustSite(t *testing.T, e *env, id int64) store.Site {
	t.Helper()
	site, err := e.st.SiteByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return site
}

// eventually waits for a page to contain want (nginx reloads hand over, and
// crashed apps come back, a moment later).
func eventually(t *testing.T, host, path, want string) string {
	t.Helper()
	body := ""
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		if body = getPath(t, host, path); strings.Contains(body, want) {
			return body
		}
	}
	t.Errorf("%s%s: no %q in\n%.600s", host, path, want, body)
	return body
}

// job waits for a job a service call started.
func (e *env) job(t *testing.T, jobID string, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	e.wait(t, jobID)
}

// failed waits for a job that must fail, and returns what it said.
func (e *env) failed(t *testing.T, jobID string, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	e.runner.Wait()
	row, err := e.st.JobByID(context.Background(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "failed" {
		t.Fatalf("job %s: %s, want it to fail", row.Kind, row.Status)
	}
	return row.Error + "\n" + row.EventsJSON
}

func TestStaticSiteLifecycle(t *testing.T) {
	const domain = "spa-it.test"
	e := setup(t)
	ctx := context.Background()
	site := newSite(t, e, sites.CreateRequest{Domain: domain, Kind: "static"})
	dir := "/home/" + site.SystemUser + "/" + domain

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"index.html": "<div id=root>spa-it</div>", "assets/app.js": "console.log(1)", "x.php": "<?php echo 1;"} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	writeAs(t, site.SystemUser, dir+"/public/build.zip", buf.String())
	job, err := e.svc.Unpack(ctx, e.actor, site, actions.FSParams{Domain: domain, Username: site.SystemUser}, "public/build.zip", "public")
	e.job(t, job, err)

	eventually(t, domain, "/", "spa-it")
	if body := getPath(t, domain, "/products/42?x=1"); !strings.HasPrefix(body, "200") || !strings.Contains(body, "spa-it") {
		t.Errorf("deep link: %.200s", body)
	}
	for path, want := range map[string]string{"/assets/app.js": "200", "/assets/gone.js": "404", "/x.php": "403", "/.env": "403"} {
		if st := status(t, domain, path); st != want {
			t.Errorf("GET %s = %s, want %s", path, st, want)
		}
	}
	if out, _ := exec.Command("find", dir, "-user", "root", "-not", "-path", dir+"/logs/*").Output(); len(out) != 0 {
		t.Errorf("owned by root:\n%s", out)
	}

	job, err = e.svc.SetApp(ctx, e.actor, site, sites.AppFields{SPA: ptr(false)})
	e.job(t, job, err)
	eventually(t, domain, "/products/42", "404")
	if site = mustSite(t, e, site.ID); site.App.SPA {
		t.Error("the setting wasn't kept")
	}
}

const expressPackage = `{
  "name": "it",
  "private": true,
  "scripts": { "start": "node index.js" },
  "dependencies": { "express": "^5.0.0" }
}`

const expressApp = `const express = require("express");
const fs = require("fs");
const app = express();
const look = (p) => { try { fs.readdirSync(p); return "open"; } catch (e) { return e.code; } };
const read = (p) => { try { return fs.readFileSync(p, "utf8"); } catch (e) { return e.code; } };
app.get("/", (req, res) => res.send("express-it pid=" + process.pid + " proto=" + req.headers["x-forwarded-proto"]));
app.get("/env", (req, res) => res.send("[" + process.env.IT_SECRET + "]"));
app.get("/look", (req, res) => res.send(JSON.stringify({
  uid: process.getuid(), node: process.version, home: fs.readdirSync("/home"), root: fs.readdirSync("/root"),
  env: look("/etc/layte/node"), secret: read("/etc/layte/secret.key"), cgroup: read("/proc/self/cgroup"),
  write: (() => { try { fs.writeFileSync("/etc/it", "x"); return "written"; } catch (e) { return e.code; } })(),
})));
app.get("/crash", () => process.exit(3));
const keep = [];
app.get("/ram", (req, res) => { for (;;) keep.push(Buffer.alloc(20 << 20, 1)); });
app.listen(process.env.PORT, process.env.HOST, () => console.log("it: listening"));
`

func pidOf(body string) string {
	if _, rest, ok := strings.Cut(body, "pid="); ok {
		return strings.Fields(rest)[0]
	}
	return ""
}

func TestNodeSiteLifecycle(t *testing.T) {
	const domain, sub = "node-it.test", "api.node-it.test"
	e := setup(t)
	ctx := context.Background()
	systemNode, _ := exec.LookPath("node")
	site := newSite(t, e, sites.CreateRequest{Domain: domain, Kind: "node"})
	user, unit := site.SystemUser, "layte-app-"+domain+".service"
	dir := "/home/" + user + "/" + domain
	eventually(t, domain, "/", "node-it.test is ready")
	if now, _ := exec.LookPath("node"); now != systemNode {
		t.Errorf("the system's node changed: %q → %q", systemNode, now)
	}

	// The user's own code: Express, from npm.
	exec.Command("rm", dir+"/app/server.js").Run()
	writeAs(t, user, dir+"/app/package.json", expressPackage)
	writeAs(t, user, dir+"/app/index.js", expressApp)
	job, err := e.svc.InstallApp(ctx, e.actor, site, false)
	e.job(t, job, err)
	first := eventually(t, domain, "/", "express-it")
	if !strings.Contains(first, "proto=http") {
		t.Errorf("headers: %s", first)
	}

	// Variables: the app sees them, the panel only their names.
	job, err = e.svc.SetAppVars(ctx, e.actor, site, map[string]string{"IT_SECRET": `s3cr3t "q" $HOME \n #x`}, nil)
	e.job(t, job, err)
	eventually(t, domain, "/env", `[s3cr3t "q" $HOME \n #x]`)
	st, err := e.svc.AppStatus(ctx, e.actor, site)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("status: %+v", st)
	if st.State != "active" || !st.Enabled || st.HTTPStatus != 200 || st.Exposed || st.MemoryBytes < 10<<20 || strings.Join(st.Variables, ",") != "IT_SECRET" {
		t.Errorf("status: %+v", st)
	}
	if fi, err := os.Stat("/etc/layte/node/" + domain + ".env"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("variables file: %v %v", fi, err)
	}

	// It sees only its own site, as its own user, on a read-only system.
	look := getPath(t, domain, "/look")
	t.Log(look)
	for _, want := range []string{`"home":["` + user + `"]`, `"root":[]`, `"write":"EROFS"`, `"node":"v24.`, unit} {
		if !strings.Contains(look, want) {
			t.Errorf("no %s in what the app sees", want)
		}
	}
	for _, bad := range []string{`"uid":0`, `"env":"open"`} {
		if strings.Contains(look, bad) {
			t.Errorf("the app has %s", bad)
		}
	}

	// A crash, and too much RAM: it comes back by itself.
	getPath(t, domain, "/crash")
	second := eventually(t, domain, "/", "express-it")
	if pidOf(first) == pidOf(second) {
		t.Error("the app didn't restart after a crash")
	}
	job, err = e.svc.SetApp(ctx, e.actor, site, sites.AppFields{MemoryMB: 128})
	e.job(t, job, err)
	site = mustSite(t, e, site.ID)
	eventually(t, domain, "/", "express-it")
	if body := getPath(t, domain, "/ram"); !strings.HasPrefix(body, "502") {
		t.Errorf("RAM hog: %.100s", body)
	}
	if out, _ := exec.Command("journalctl", "-u", unit, "--no-pager", "-n", "50").Output(); !strings.Contains(string(out), "oom-kill") {
		t.Errorf("no OOM kill in the journal:\n%s", out)
	}
	eventually(t, domain, "/", "express-it")

	// A start command that doesn't work: the old one comes back.
	job, err = e.svc.SetApp(ctx, e.actor, site, sites.AppFields{Start: "nope.js"})
	if msg := e.failed(t, job, err); !strings.Contains(msg, "previous settings again") || !strings.Contains(msg, "nope.js") {
		t.Errorf("failed start: %s", msg)
	}
	eventually(t, domain, "/", "express-it")
	job, err = e.svc.SetApp(ctx, e.actor, site, sites.AppFields{Start: "index.js"})
	e.job(t, job, err)
	site = mustSite(t, e, site.ID)
	eventually(t, domain, "/", "express-it")

	// Logs, and their rotation.
	if b, _ := os.ReadFile(dir + "/logs/app.log"); !strings.Contains(string(b), "it: listening") {
		t.Errorf("app.log: %.300s", b)
	}
	if out, err := exec.Command("logrotate", "-f", "-s", filepath.Join(t.TempDir(), "state"), "/etc/logrotate.d/layte-app-"+domain).CombinedOutput(); err != nil {
		t.Errorf("logrotate: %v %s", err, out)
	}
	if _, err := os.Stat(dir + "/logs/app.log.1.gz"); err != nil {
		t.Errorf("not rotated: %v", err)
	}

	// Stop and start.
	job, err = e.svc.ControlApp(ctx, e.actor, site, "stop")
	e.job(t, job, err)
	if s := systemctlShow(t, unit, "UnitFileState"); s != "disabled" {
		t.Errorf("stopped app is %s", s)
	}
	if st := status(t, domain, "/"); st != "502" {
		t.Errorf("stopped app answers %s", st)
	}
	job, err = e.svc.ControlApp(ctx, e.actor, site, "start")
	e.job(t, job, err)

	// A site login with limits: the app moves into its slice, and out again.
	uid, err := e.st.CreateSiteUser(ctx, "nodeit", "x", site.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := e.st.UserByID(ctx, uid)
	if err := e.svc.SetAccountLimits(ctx, e.actor, u, store.Limits{CPUPercent: 80, MemoryMB: 400}); err != nil {
		t.Fatal(err)
	}
	slice := sliceOf(t, user)
	eventually(t, domain, "/look", slice)
	child := newSite(t, e, sites.CreateRequest{Domain: sub, Kind: "node", ParentSiteID: site.ID})
	eventually(t, sub, "/", sub+" is ready")
	if child.SystemUser != user || child.App.Port == site.App.Port {
		t.Errorf("subdomain: %+v", child)
	}
	if got := systemctlShow(t, "layte-app-"+sub+".service", "Slice"); got != slice {
		t.Errorf("the subdomain's app is in %s", got)
	}
	job, err = e.svc.Delete(ctx, e.actor, child, sites.DeleteRequest{ConfirmDomain: sub, RemoveFiles: true})
	e.job(t, job, err)
	eventually(t, domain, "/", "express-it")
	u, _ = e.st.UserByID(ctx, uid)
	if err := e.svc.ReleaseAccount(ctx, e.actor, u); err != nil {
		t.Fatal(err)
	}
	if body := eventually(t, domain, "/look", unit); strings.Contains(body, slice) {
		t.Error("the app is still in the login's slice")
	}
	nginxTestOK(t)
}

// TestNextSite installs and builds a Next.js app. A small VM can run out of
// RAM: that must be said, and must not hurt the running app.
func TestNextSite(t *testing.T) {
	const domain = "next-it.test"
	e := setup(t)
	ctx := context.Background()
	site := newSite(t, e, sites.CreateRequest{Domain: domain, Kind: "node"})
	app := "/home/" + site.SystemUser + "/" + domain + "/app"
	exec.Command("runuser", "-u", site.SystemUser, "--", "mkdir", "-p", app+"/pages").Run()
	writeAs(t, site.SystemUser, app+"/package.json", `{
  "name": "next-it", "private": true,
  "scripts": { "build": "next build", "start": "next start" },
  "dependencies": { "next": "latest", "react": "latest", "react-dom": "latest" }
}`)
	writeAs(t, site.SystemUser, app+"/pages/index.js", `export const getServerSideProps = async () => ({ props: { n: 41 + 1 } });
export default function Home({ n }) { return <h1>next-it {n}</h1>; }`)
	job, err := e.svc.InstallApp(ctx, e.actor, site, true)
	if err != nil {
		t.Fatal(err)
	}
	e.runner.Wait()
	row, _ := e.st.JobByID(ctx, job)
	if row.Status != "succeeded" {
		if !strings.Contains(row.Error, "more RAM than the server can spare") || !strings.Contains(row.EventsJSON, "upload the result") {
			log, _ := os.ReadFile("/home/" + site.SystemUser + "/" + domain + "/logs/deploy.log")
			t.Fatalf("build: %s\n%s\n%s", row.Error, row.EventsJSON, log)
		}
		eventually(t, domain, "/", "next-it.test is ready") // still the old process
		t.Skip("not enough RAM here to build Next.js; that is reported well: " + row.Error)
	}
	eventually(t, domain, "/", "next-it")
	st, _ := e.svc.AppStatus(ctx, e.actor, site)
	t.Logf("Next.js runs in %d MB", st.MemoryBytes>>20)
}

// TestNodeReboot checks that an app starts with the server, in two runs
// around a reboot of the VM: LAYTE_IT_REBOOT=before, then =after.
func TestNodeReboot(t *testing.T) {
	const domain, user = "boot-it.test", "bootittest"
	e := setup(t)
	ctx := context.Background()
	switch os.Getenv("LAYTE_IT_REBOOT") {
	case "before":
		job, _, err := e.svc.Create(ctx, e.actor, sites.CreateRequest{Domain: domain, Username: user, Kind: "node"})
		e.job(t, job, err)
	case "after":
		eventually(t, domain, "/", "is ready")
		id, err := e.st.CreateSite(ctx, store.Site{Domain: domain, SystemUser: user, RootPath: "/home/" + user + "/" + domain + "/public", Managed: true,
			Source: "created", Kind: "node", Status: "active", App: store.App{Node: "24", Start: "start", MemoryMB: 512, Port: 21000}})
		if err != nil {
			t.Fatal(err)
		}
		job, err := e.svc.Delete(ctx, e.actor, mustSite(t, e, id), sites.DeleteRequest{ConfirmDomain: domain, RemoveFiles: true})
		e.job(t, job, err)
		if _, err := os.Stat("/home/" + user); err == nil {
			t.Error("home folder left behind")
		}
	default:
		t.Skip("set LAYTE_IT_REBOOT=before|after")
	}
}

package api

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/system"
)

// makeSite creates a site through the API and returns its id.
func makeSite(t *testing.T, c *client, req map[string]any) int64 {
	t.Helper()
	st, body := c.do("POST", "/api/v1/sites", req)
	if st != 202 {
		t.Fatalf("create %v: %d %v", req["domain"], st, body)
	}
	if job := waitJob(t, c, body["job_id"].(string)); job["status"] != "succeeded" {
		t.Fatalf("create %v: %v", req["domain"], job)
	}
	return int64(body["site_id"].(float64))
}

// runJob calls an endpoint that starts a job and waits for it.
func runJob(t *testing.T, c *client, method, path string, req any) map[string]any {
	t.Helper()
	st, body := c.do(method, path, req)
	if st != 202 {
		t.Fatalf("%s %s: %d %v", method, path, st, body)
	}
	return waitJob(t, c, body["job_id"].(string))
}

func TestStaticSite(t *testing.T) {
	_, c, deps := siteEnv(t)
	for name, req := range map[string]map[string]any{
		"with PHP":        {"domain": "s.test", "kind": "static", "php_version": "8.3"},
		"with a database": {"domain": "s.test", "kind": "static", "create_db": true},
		"with an app":     {"domain": "s.test", "kind": "static", "app": map[string]any{"start": "start"}},
		"PHP with an app": {"domain": "s.test", "php_version": "8.3", "app": map[string]any{"spa": true}},
	} {
		if st, body := c.do("POST", "/api/v1/sites", req); st != 400 {
			t.Errorf("%s: %d %v", name, st, body)
		}
	}
	id := makeSite(t, c, map[string]any{"domain": "s.test", "kind": "static"})
	site := fmt.Sprintf("/api/v1/sites/%d", id)
	_, s := c.do("GET", site, nil)
	if s["kind"] != "static" || s["php_version"] != "" || s["fpm_pool"] != "" || s["app"].(map[string]any)["spa"] != true {
		t.Errorf("site: %v", s)
	}
	vhost := func() string {
		b, err := deps.FS.ReadFile("/etc/nginx/sites-available/layte-s.test.conf")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if v := vhost(); !strings.Contains(v, "try_files $uri $uri/ /index.html;") || strings.Contains(v, "fastcgi") {
		t.Errorf("vhost:\n%s", v)
	}
	if exists(t, deps.FS, "/etc/php/8.3/fpm/pool.d/layte-s.test.conf") || exists(t, deps.FS, "/etc/systemd/system/layte-app-s.test.service") {
		t.Error("a static site got PHP or a service")
	}

	// The option survives other changes to the vhost.
	if job := runJob(t, c, "PUT", site+"/app", map[string]any{"spa": false}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if job := runJob(t, c, "PUT", site+"/redirects", map[string]any{"redirects": []map[string]any{{"from": "/a", "to": "/b", "code": 301}}}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if job := runJob(t, c, "POST", site+"/ssl", map[string]any{"email": "a@example.com"}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if v := vhost(); strings.Contains(v, "/index.html;") || !strings.Contains(v, "listen 443") || !strings.Contains(v, "layte-redirects/s.test.conf") {
		t.Errorf("vhost after the changes:\n%s", v)
	}

	if job := runJob(t, c, "DELETE", site, map[string]any{"confirm_domain": "s.test", "remove_files": true}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if exists(t, deps.FS, "/home/stest") || exists(t, deps.FS, "/etc/nginx/sites-available/layte-s.test.conf") {
		t.Error("left behind")
	}
}

func TestNodeSite(t *testing.T) {
	env, c, deps := siteEnv(t)
	fr := deps.Runner.(*system.FakeRunner)
	for name, app := range map[string]map[string]any{
		"old Node.js":       {"node": "20"},
		"a shell command":   {"start": "start; reboot"},
		"a file above":      {"start": "../server.js"},
		"too little memory": {"memory_mb": 10},
		"SPA option":        {"spa": true},
	} {
		if st, body := c.do("POST", "/api/v1/sites", map[string]any{"domain": "n.test", "kind": "node", "app": app}); st != 400 {
			t.Errorf("%s: %d %v", name, st, body)
		}
	}
	_, v := c.do("GET", "/api/v1/node/versions", nil)
	if list := v["versions"].([]any); len(list) != 3 || list[0].(map[string]any)["major"] != "26" {
		t.Errorf("versions: %v", v)
	}

	id := makeSite(t, c, map[string]any{"domain": "n.test", "kind": "node", "create_db": true, "app": map[string]any{"node": "22"}})
	other := makeSite(t, c, map[string]any{"domain": "m.test", "kind": "node"})
	site := fmt.Sprintf("/api/v1/sites/%d", id)
	_, s := c.do("GET", site, nil)
	app := s["app"].(map[string]any)
	if s["kind"] != "node" || s["status"] != "active" || app["port"] != 21000.0 || app["node"] != "22" || app["start"] != "start" || app["memory_mb"] != 512.0 {
		t.Errorf("site: %v", s)
	}
	if _, m := c.do("GET", fmt.Sprintf("/api/v1/sites/%d", other), nil); m["app"].(map[string]any)["port"] != 21001.0 {
		t.Errorf("the second app's port: %v", m["app"])
	}
	const unitPath = "/etc/systemd/system/layte-app-n.test.service"
	read := func(p string) string {
		b, err := deps.FS.ReadFile(p)
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	if v := read("/etc/nginx/sites-available/layte-n.test.conf"); !strings.Contains(v, "proxy_pass http://127.0.0.1:21000;") {
		t.Errorf("vhost:\n%s", v)
	}
	_, st := c.do("GET", site+"/app", nil)
	if st["build_memory_mb"] != float64(1175-128) || st["plan_memory_mb"] != nil {
		t.Errorf("RAM for a build: %v", st)
	}
	if st["state"] != "active" || st["enabled"] != true || st["node_version"] != "22.24.0" || st["http_status"] != 200.0 {
		t.Errorf("status: %v", st)
	}

	// Settings.
	if job := runJob(t, c, "PUT", site+"/app", map[string]any{"node": "24", "start": "server.js", "memory_mb": 256}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if u := read(unitPath); !strings.Contains(u, "/24.24.0/bin/node server.js\n") || !strings.Contains(u, "MemoryMax=256M") || !strings.Contains(u, "PORT=21000") {
		t.Errorf("unit:\n%s", u)
	}
	if st, _ := c.do("PUT", site+"/app", map[string]any{"start": "server.js"}); st != 400 {
		t.Errorf("nothing changed: %d", st)
	}

	// Variables: the values are write-only.
	const value = "s3cr3t-value"
	if job := runJob(t, c, "PUT", site+"/app/variables", map[string]any{"set": map[string]string{"API_TOKEN": value}}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if f := read("/etc/layte/node/n.test.env"); !strings.Contains(f, "\nAPI_TOKEN=\""+value+"\"\n") {
		t.Errorf("variables file:\n%s", f)
	}
	if _, st := c.do("GET", site+"/app", nil); fmt.Sprint(st["variables"]) != "[API_TOKEN]" {
		t.Errorf("variables: %v", st["variables"])
	}
	for name, set := range map[string]map[string]string{"PORT": {"PORT": "1"}, "bad name": {"A B": "1"}, "two lines": {"A": "1\nB=2"}} {
		if st, body := c.do("PUT", site+"/app/variables", map[string]any{"set": set}); st != 400 {
			t.Errorf("%s: %d %v", name, st, body)
		}
	}
	var leaks int
	env.st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM audit_log WHERE args_json LIKE '%'||?||'%') + (SELECT COUNT(*) FROM jobs WHERE events_json||result_json||error LIKE '%'||?||'%') + (SELECT COUNT(*) FROM sites WHERE app_json LIKE '%'||?||'%')`, value, value, value).Scan(&leaks)
	if leaks != 0 {
		t.Error("a variable's value is in the audit log, a job or the site row")
	}
	for _, cmd := range fr.CallList() {
		if strings.Contains(cmd, value) {
			t.Errorf("a variable's value in argv: %s", cmd)
		}
	}

	// Stop keeps it off, also through a change of settings.
	if job := runJob(t, c, "POST", site+"/app/stop", nil); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	runJob(t, c, "PUT", site+"/app", map[string]any{"memory_mb": 300})
	if _, st := c.do("GET", site+"/app", nil); st["state"] != "inactive" || st["enabled"] != false {
		t.Errorf("after stop: %v", st)
	}
	for _, op := range []string{"start", "restart", "update"} {
		if job := runJob(t, c, "POST", site+"/app/"+op, nil); job["status"] != "succeeded" {
			t.Errorf("%s: %v", op, job)
		}
	}
	if st, _ := c.do("POST", site+"/app/explode", nil); st != 404 {
		t.Errorf("unknown operation: %d", st)
	}
	if job := runJob(t, c, "POST", site+"/app/install", map[string]any{"build": true}); job["status"] != "succeeded" {
		t.Errorf("install: %v", job)
	}

	if job := runJob(t, c, "DELETE", site, map[string]any{"confirm_domain": "n.test", "remove_files": true, "drop_db": true}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	for _, p := range []string{unitPath, "/etc/layte/node/n.test.env", "/etc/logrotate.d/layte-app-n.test", "/home/ntest"} {
		if exists(t, deps.FS, p) {
			t.Errorf("%s left behind", p)
		}
	}
	// Its port is free again.
	if _, s := c.do("GET", fmt.Sprintf("/api/v1/sites/%d", makeSite(t, c, map[string]any{"domain": "o.test", "kind": "node"})), nil); s["app"].(map[string]any)["port"] != 21000.0 {
		t.Errorf("port of the next site: %v", s["app"])
	}
}

// PHP-only features are refused by the server on sites without PHP.
func TestPHPFeaturesRefused(t *testing.T) {
	_, c, _ := siteEnv(t)
	for _, kind := range []string{"static", "node"} {
		id := makeSite(t, c, map[string]any{"domain": kind + ".test", "kind": kind})
		for _, r := range []struct {
			method, path string
			body         any
		}{
			{"POST", "/php", map[string]any{"version": "8.3"}},
			{"PUT", "/php-settings", map[string]any{"memory_limit": "512M"}},
			{"PUT", "/php-shell", map[string]any{"block": true}},
			{"PUT", "/page-cache", map[string]any{"enabled": true}},
			{"POST", "/page-cache/purge", nil},
			{"PUT", "/object-cache", map[string]any{"enabled": true}},
			{"POST", "/object-cache/flush", nil},
			{"GET", "/wp-admin", nil},
			{"GET", "/wp-debug", nil},
			{"PUT", "/wp-debug", map[string]any{"enabled": true}},
		} {
			if st, body := c.do(r.method, fmt.Sprintf("/api/v1/sites/%d%s", id, r.path), r.body); st < 400 || st >= 500 {
				t.Errorf("%s: %s %s = %d %v, want a refusal", kind, r.method, r.path, st, body)
			}
		}
	}
	// … and the app's endpoints on a PHP site.
	id := makeSite(t, c, map[string]any{"domain": "php.test", "php_version": "8.3"})
	for _, r := range [][2]string{{"GET", "/app"}, {"PUT", "/app"}, {"PUT", "/app/variables"}, {"POST", "/app/restart"}, {"POST", "/app/install"}} {
		if st, body := c.do(r[0], fmt.Sprintf("/api/v1/sites/%d%s", id, r[1]), map[string]any{}); st != 400 {
			t.Errorf("PHP site: %s %s = %d %v, want 400", r[0], r[1], st, body)
		}
	}
}

// A failed create leaves nothing; failed settings put the old ones back.
func TestNodeSiteRollsBack(t *testing.T) {
	_, c, deps := siteEnv(t)
	fr := deps.Runner.(*system.FakeRunner)
	orig := fr.Handle
	broken := ""
	fr.Handle = func(cmd system.Cmd) (system.Result, error) {
		if broken != "" && strings.HasPrefix(cmd.String(), "/usr/bin/systemctl restart layte-app-") {
			if b, _ := deps.FS.ReadFile("/etc/systemd/system/layte-app-n.test.service"); strings.Contains(string(b), broken) {
				return system.Result{Stderr: []byte("it broke")}, &system.ExitError{Bin: cmd.Bin, ExitCode: 1}
			}
		}
		return orig(cmd)
	}
	broken = "--run start"
	st, body := c.do("POST", "/api/v1/sites", map[string]any{"domain": "n.test", "kind": "node"})
	if st != 202 {
		t.Fatal(body)
	}
	job := waitJob(t, c, body["job_id"].(string))
	if msg, _ := job["error"].(string); job["status"] != "failed" || !strings.Contains(msg, "it broke") || !strings.Contains(msg, "rolled back") {
		t.Fatalf("job: %v", job)
	}
	for _, p := range []string{"/home/ntest", "/etc/systemd/system/layte-app-n.test.service", "/etc/logrotate.d/layte-app-n.test", "/etc/nginx/sites-available/layte-n.test.conf"} {
		if exists(t, deps.FS, p) {
			t.Errorf("%s left behind", p)
		}
	}

	broken = ""
	site := fmt.Sprintf("/api/v1/sites/%d", makeSite(t, c, map[string]any{"domain": "n.test", "kind": "node"}))
	broken = "bad.js"
	job = runJob(t, c, "PUT", site+"/app", map[string]any{"start": "bad.js"})
	if msg, _ := job["error"].(string); job["status"] != "failed" || !strings.Contains(msg, "previous settings again") {
		t.Errorf("job: %v", job)
	}
	if b, _ := deps.FS.ReadFile("/etc/systemd/system/layte-app-n.test.service"); !strings.Contains(string(b), "--run start") {
		t.Errorf("unit wasn't put back:\n%s", b)
	}
	if _, s := c.do("GET", site, nil); s["app"].(map[string]any)["start"] != "start" {
		t.Errorf("saved: %v", s["app"])
	}
}

// A login's Node.js app and static site run inside its limits, and come out
// again when the login goes.
func TestNodeSiteOfSiteLogin(t *testing.T) {
	env, admin, deps := siteEnv(t)
	main := makeSite(t, admin, map[string]any{"domain": "client.test", "kind": "node"})
	unit := func(domain string) string {
		b, err := deps.FS.ReadFile("/etc/systemd/system/layte-app-" + domain + ".service")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	st, u := admin.do("POST", "/api/v1/users", map[string]any{"username": "client", "site_id": main, "max_subdomains": 5, "memory_mb": 512})
	if st != 201 && st != 200 {
		t.Fatalf("create login: %d %v", st, u)
	}
	if !strings.Contains(unit("client.test"), "\nSlice=layte-acct-u") {
		t.Errorf("the main site's app isn't in the login's limits:\n%s", unit("client.test"))
	}
	c := env.signIn(t, "client")
	app := makeSite(t, c, map[string]any{"domain": "app.client.test", "kind": "node"})
	makeSite(t, c, map[string]any{"domain": "www2.client.test", "kind": "static"})
	if !strings.Contains(unit("app.client.test"), "\nSlice=layte-acct-u") || !strings.Contains(unit("app.client.test"), "\nUser=clienttest\n") {
		t.Errorf("the subdomain's app:\n%s", unit("app.client.test"))
	}
	if job := runJob(t, c, "POST", fmt.Sprintf("/api/v1/sites/%d/app/restart", app), nil); job["status"] != "succeeded" {
		t.Error(job)
	}
	// RAM for a build: the login gets its plan's, the admin also sees the server's.
	_, ls := c.do("GET", fmt.Sprintf("/api/v1/sites/%d/app", app), nil)
	_, as := admin.do("GET", fmt.Sprintf("/api/v1/sites/%d/app", app), nil)
	used := int(ls["memory_bytes"].(float64)) >> 20
	if ls["total_memory_mb"] != 0.0 || ls["free_memory_mb"] != 0.0 || ls["plan_memory_mb"] != 512.0 || ls["build_memory_mb"] != float64(512-used) {
		t.Errorf("RAM as the login: %v", ls)
	}
	if as["total_memory_mb"] != 1967.0 || as["free_memory_mb"] != 1175.0 || as["build_memory_mb"] != ls["build_memory_mb"] {
		t.Errorf("RAM as the admin: %v", as)
	}

	user := u["user"].(map[string]any)["id"]
	if st, body := admin.do("DELETE", fmt.Sprintf("/api/v1/users/%v", user), nil); st >= 300 {
		t.Fatalf("delete login: %d %v", st, body)
	}
	for _, d := range []string{"client.test", "app.client.test"} {
		if strings.Contains(unit(d), "Slice=") {
			t.Errorf("%s is still in the deleted login's limits", d)
		}
	}
}

func TestUnpackZip(t *testing.T) {
	_, c, deps := siteEnv(t)
	site := fmt.Sprintf("/api/v1/sites/%d", makeSite(t, c, map[string]any{"domain": "s.test", "kind": "static"}))
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, _ := w.Create("index.html")
	f.Write([]byte("built"))
	w.Close()
	deps.FS.WriteFileAtomic("/home/stest/s.test/dist.zip", b.Bytes(), 0o644)
	if job := runJob(t, c, "POST", site+"/unpack", map[string]any{"path": "dist.zip", "to": "public"}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if got, _ := deps.FS.ReadFile("/home/stest/s.test/public/index.html"); string(got) != "built" {
		t.Errorf("index.html = %q", got)
	}
	for _, req := range []map[string]any{{"path": "public/index.html", "to": "public"}, {"path": "dist.zip", "to": "../x"}, {"path": "../dist.zip", "to": ""}} {
		if st, body := c.do("POST", site+"/unpack", req); st != 400 {
			t.Errorf("%v: %d %v", req, st, body)
		}
	}
	if job := runJob(t, c, "POST", site+"/unpack", map[string]any{"path": "missing.zip", "to": "public"}); job["status"] != "failed" {
		t.Error(job)
	}
}

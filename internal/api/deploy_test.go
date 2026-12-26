package api

import (
	"fmt"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/system"
)

func deploySite(t *testing.T, c *client, id int64) map[string]any {
	t.Helper()
	_, s := c.do("GET", fmt.Sprintf("/api/v1/sites/%d", id), nil)
	return s["app"].(map[string]any)
}

func TestDeployNodeSite(t *testing.T) {
	_, c, deps := siteEnv(t)
	fr := deps.Runner.(*system.FakeRunner)
	id := makeSite(t, c, map[string]any{"domain": "g.test", "kind": "node", "app": map[string]any{"preset": "shopify-app"}})
	site := fmt.Sprintf("/api/v1/sites/%d", id)
	if app := deploySite(t, c, id); app["preset"] != "shopify-app" || app["setup"] != "setup" {
		t.Errorf("preset: %v", app)
	}
	for name, req := range map[string]map[string]any{
		"ext::":        {"repo": "ext::sh -c id"},
		"a file":       {"repo": "file:///etc"},
		"an option":    {"repo": "-oProxyCommand=id"},
		"up":           {"repo": "https://github.com/a/b", "subdir": "../x"},
		"build folder": {"repo": "https://github.com/a/b", "output": "dist"},
	} {
		if st, body := c.do("PUT", site+"/app/source", req); st != 400 {
			t.Errorf("%s: %d %v", name, st, body)
		}
	}
	for _, op := range []string{"deploy", "rollback"} {
		if st, _ := c.do("POST", site+"/app/"+op, nil); st != 400 {
			t.Errorf("%s before there is anything: %d", op, st)
		}
	}
	if st, s := c.do("PUT", site+"/app/source", map[string]any{"repo": " https://github.com/a/b ", "subdir": "apps/", "branch": "main", "setup": "setup"}); st != 200 || s["app"].(map[string]any)["subdir"] != "apps" {
		t.Fatalf("source: %d %v", st, s)
	}
	unit := func() string {
		b, _ := deps.FS.ReadFile("/etc/systemd/system/layte-app-g.test.service")
		return string(b)
	}
	// The subfolder isn't in the (fake) repository: nothing changes.
	if job := runJob(t, c, "POST", site+"/app/deploy", nil); job["status"] != "failed" || !strings.Contains(job["error"].(string), "no such subfolder") {
		t.Errorf("wrong subfolder: %v", job)
	}
	if !strings.Contains(unit(), "g.test/app\n") || deploySite(t, c, id)["can_roll_back"] != nil {
		t.Errorf("a failed deploy changed the site:\n%s", unit())
	}

	c.do("PUT", site+"/app/source", map[string]any{"repo": "https://github.com/a/b", "setup": "setup"})
	var dirs []string
	for range 3 {
		if job := runJob(t, c, "POST", site+"/app/deploy", nil); job["status"] != "succeeded" {
			t.Fatal(job)
		}
		dir := deploySite(t, c, id)["current"].(map[string]any)["dir"].(string)
		dirs = append(dirs, dir)
		if !strings.Contains(unit(), "WorkingDirectory=/home/gtest/g.test/"+dir+"\n") {
			t.Errorf("unit isn't on %s:\n%s", dir, unit())
		}
	}
	if !strings.Contains(strings.Join(fr.CallList(), "\n"), "npm-cli.js run setup") {
		t.Error("the setup script didn't run")
	}
	for i, want := range []bool{false, true, true} {
		if exists(t, deps.FS, "/home/gtest/g.test/"+dirs[i]) != want {
			t.Errorf("version %d kept: %v", i, !want)
		}
	}
	for _, want := range []string{dirs[1], dirs[2]} { // back, and forth
		if job := runJob(t, c, "POST", site+"/app/rollback", nil); job["status"] != "succeeded" {
			t.Fatal(job)
		}
		if app := deploySite(t, c, id); app["current"].(map[string]any)["dir"] != want || app["repo"] != "https://github.com/a/b" {
			t.Errorf("rolled back to %v, want %s", app, want)
		}
	}
	// Installing the uploaded app switches to it, and can be undone.
	if job := runJob(t, c, "POST", site+"/app/install", map[string]any{}); job["status"] != "succeeded" || !strings.Contains(unit(), "g.test/app\n") {
		t.Errorf("back to the upload: %v\n%s", job, unit())
	}
	if app := deploySite(t, c, id); app["previous"].(map[string]any)["dir"] != dirs[2] {
		t.Errorf("after the upload: %v", app)
	}
}

func TestDeployStaticSite(t *testing.T) {
	env, c, deps := siteEnv(t)
	id := makeSite(t, c, map[string]any{"domain": "d.test", "kind": "static"})
	site := fmt.Sprintf("/api/v1/sites/%d", id)
	if st, _ := c.do("PUT", site+"/app/source", map[string]any{"repo": "https://github.com/a/b", "setup": "x"}); st != 400 {
		t.Errorf("setup script on a static site: %d", st)
	}
	st, key := c.do("POST", site+"/app/deploy-key", nil)
	if st != 200 || !strings.HasPrefix(key["public_key"].(string), "ssh-ed25519 ") || len(key) != 1 {
		t.Fatalf("deploy key: %d %v", st, key)
	}
	if job := runJob(t, c, "PUT", site+"/app/variables", map[string]any{"set": map[string]string{"VITE_API": "https://api.test"}}); job["status"] != "succeeded" {
		t.Error(job)
	}
	if _, s := c.do("GET", site+"/app", nil); s["deploy_key"] != key["public_key"] || fmt.Sprint(s["variables"]) != "[VITE_API]" {
		t.Errorf("status: %v", s)
	}
	c.do("PUT", site+"/app/source", map[string]any{"repo": "git@github.com:a/b.git"})
	if job := runJob(t, c, "POST", site+"/app/deploy", nil); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	page := func() string {
		b, _ := deps.FS.ReadFile("/home/dtest/d.test/public/index.html")
		return string(b)
	}
	if !strings.Contains(page(), "Built from Git") || deploySite(t, c, id)["current"].(map[string]any)["commit"] == nil {
		t.Errorf("live: %q", page())
	}
	if job := runJob(t, c, "POST", site+"/app/rollback", nil); job["status"] != "succeeded" || !strings.Contains(page(), "is ready") {
		t.Errorf("rolled back: %v %q", job, page())
	}
	private, _ := deps.FS.ReadFile("/etc/layte/deploy/d.test")
	secret := strings.Split(string(private), "\n")[2]
	var leaks int
	env.st.DB.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE args_json LIKE '%'||?||'%' OR args_json LIKE '%api.test%'`, secret).Scan(&leaks)
	if secret == "" || leaks != 0 {
		t.Errorf("secrets in the audit log: %d", leaks)
	}
	if job := runJob(t, c, "DELETE", site, map[string]any{"confirm_domain": "d.test", "remove_files": true}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	for _, p := range []string{"/etc/layte/deploy/d.test", "/etc/layte/node/d.test.env"} {
		if exists(t, deps.FS, p) {
			t.Errorf("%s left behind", p)
		}
	}
}

func TestDeployLaravelSite(t *testing.T) {
	env, admin, deps := siteEnv(t)
	id := makeSite(t, admin, map[string]any{"domain": "l.test", "kind": "laravel", "php_version": "8.3"})
	c := env.siteUser(t, "client", id) // the site's own login may do all of it
	site := fmt.Sprintf("/api/v1/sites/%d", id)
	for name, req := range map[string]map[string]any{
		"setup script": {"repo": "https://github.com/a/b", "setup": "x"}, "build folder": {"repo": "https://github.com/a/b", "output": "dist"},
	} {
		if st, _ := c.do("PUT", site+"/app/source", req); st != 400 {
			t.Errorf("%s: %d", name, st)
		}
	}
	// What is only for Node.js and static sites stays that way.
	for path, body := range map[string]any{"/app/variables": map[string]any{"set": map[string]string{"A": "b"}}, "/app": map[string]any{"spa": true}} {
		if st, _ := c.do("PUT", site+path, body); st != 400 {
			t.Errorf("PUT %s: %d", path, st)
		}
	}
	if st, _ := c.do("POST", site+"/app/deploy-key", nil); st != 200 {
		t.Errorf("deploy key: %d", st)
	}
	if st, s := c.do("GET", site+"/app", nil); st != 200 || s["deploy_key"] == nil || s["build_memory_mb"] == nil {
		t.Errorf("status: %d %v", st, s)
	}
	if st, _ := c.do("PUT", site+"/app/source", map[string]any{"repo": "git@github.com:a/b.git"}); st != 200 {
		t.Fatal(st)
	}
	index := func() string {
		b, _ := deps.FS.ReadFile("/home/ltest/l.test/public/index.php")
		return string(b)
	}
	dotenv, _ := deps.FS.ReadFile("/home/ltest/l.test/.env")
	// The project Layte created has no admin panel; the repository's has.
	if st, s := c.do("GET", site+"/laravel-admin", nil); st != 200 || s["filament"] != false {
		t.Errorf("admin panel: %d %v", st, s)
	}
	if st, e := c.do("POST", site+"/laravel-admin", map[string]any{"name": "Bob", "email": "bob@example.com"}); st != 409 || errCode(e) != "no_filament" {
		t.Errorf("admin user without a panel: %d %v", st, e)
	}
	if job := runJob(t, c, "POST", site+"/app/deploy", nil); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	app := deploySite(t, c, id)
	if cur := app["current"].(map[string]any); !strings.Contains(index(), "Built from Git") || cur["commit"] == nil || cur["dir"] != nil || app["can_roll_back"] != true {
		t.Errorf("live: %q %v", index(), app)
	}
	testLaravelAdminUser(t, env, c, site)
	if after, _ := deps.FS.ReadFile("/home/ltest/l.test/.env"); string(after) != string(dotenv) || len(after) == 0 {
		t.Errorf(".env changed:\n%s", after)
	}
	if left, _ := deps.FS.Glob("/home/ltest/l.test/releases/2*"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if job := runJob(t, c, "POST", site+"/app/rollback", nil); job["status"] != "succeeded" || strings.Contains(index(), "Built from Git") {
		t.Errorf("rolled back: %v %q", job, index())
	}
	if job := runJob(t, admin, "DELETE", site, map[string]any{"confirm_domain": "l.test", "remove_files": true}); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	if exists(t, deps.FS, "/etc/layte/deploy/l.test") {
		t.Error("the deploy key outlives the site")
	}
}

// testLaravelAdminUser: the password is in the answer, and nowhere else.
func testLaravelAdminUser(t *testing.T, env *testEnv, c *client, site string) {
	t.Helper()
	if st, s := c.do("GET", site+"/laravel-admin", nil); st != 200 || s["filament"] != true {
		t.Errorf("admin panel: %d %v", st, s)
	}
	for name, req := range map[string]map[string]any{
		"no name": {"name": " ", "email": "ann@example.com"}, "bad email": {"name": "Ann", "email": "ann"},
	} {
		if st, _ := c.do("POST", site+"/laravel-admin", req); st != 400 {
			t.Errorf("%s: %d", name, st)
		}
	}
	ann := map[string]any{"name": "Ann", "email": " ann@example.com "}
	st, made := c.do("POST", site+"/laravel-admin", ann)
	if st != 201 || made["allowed"] != true || made["url"] != "https://l.test/admin/login" {
		t.Fatalf("admin user: %d %v", st, made)
	}
	secrets := made["secrets"].(map[string]any)
	pw := secrets["admin_password"].(string)
	if len(pw) < 24 || secrets["admin_email"] != "ann@example.com" {
		t.Errorf("secrets: %v", secrets)
	}
	var logged, leaks int
	env.st.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(args_json LIKE '%'||?||'%'), 0) FROM audit_log WHERE action = 'laravel.admin_user' AND args_json LIKE '%ann@example.com%'`, pw).Scan(&logged, &leaks)
	if logged != 1 || leaks != 0 {
		t.Errorf("audit log: %d rows, %d with the password", logged, leaks)
	}
	if st, e := c.do("POST", site+"/laravel-admin", ann); st != 409 || errCode(e) != "user_exists" {
		t.Errorf("the same user again: %d %v", st, e)
	}
}

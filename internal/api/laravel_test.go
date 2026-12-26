package api

import (
	"fmt"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/system"
)

func TestCreateLaravelSite(t *testing.T) {
	env, c, deps := siteEnv(t)
	fr := deps.Runner.(*system.FakeRunner)

	// Refused before anything is made.
	for name, req := range map[string]map[string]any{
		"old PHP":       {"domain": "app.test", "kind": "laravel", "php_version": "8.2"},
		"and WordPress": {"domain": "app.test", "kind": "laravel", "php_version": "8.3", "wordpress": wpSite["wordpress"]},
		"unknown type":  {"domain": "app.test", "kind": "cobol", "php_version": "8.3"},
	} {
		if st, body := c.do("POST", "/api/v1/sites", req); st != 400 {
			t.Errorf("%s: %d %v", name, st, body)
		}
	}
	if exists(t, deps.FS, "/home/apptest") {
		t.Fatal("a refused request created something")
	}

	st, body := c.do("POST", "/api/v1/sites", map[string]any{"domain": "app.test", "kind": "laravel", "php_version": "8.3"})
	if st != 202 {
		t.Fatalf("create: %d %v", st, body)
	}
	if job := waitJob(t, c, body["job_id"].(string)); job["status"] != "succeeded" {
		t.Fatalf("job: %v", job)
	}
	_, sec := c.do("GET", "/api/v1/jobs/"+body["job_id"].(string)+"/secret", nil)
	dbPW := sec["secrets"].(map[string]any)["db_password"].(string)
	site := fmt.Sprintf("/api/v1/sites/%v", body["site_id"])
	if _, s := c.do("GET", site, nil); s["kind"] != "laravel" || s["status"] != "active" || s["db_name"] != "apptest" || s["wordpress"] != false {
		t.Errorf("site: %v", s)
	}

	const dir = "/home/apptest/app.test"
	for p, want := range map[string]bool{"/artisan": true, "/public/index.php": true, "/logs": true, "/public/index.html": false, "/tmp/laravel-new": false} {
		if exists(t, deps.FS, dir+p) != want {
			t.Errorf("%s exists = %v", p, !want)
		}
	}
	read := func(p string) string {
		b, err := deps.FS.ReadFile(p)
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	dotenv := read(dir + "/.env")
	for _, want := range []string{"APP_ENV=production\n", "APP_DEBUG=false\n", "APP_KEY=base64:", "APP_URL=http://app.test\n", "DB_CONNECTION=mysql\n", "\nDB_DATABASE=apptest\n", "\nDB_PASSWORD=" + dbPW + "\n", "QUEUE_CONNECTION=sync\n"} {
		if !strings.Contains(dotenv, want) {
			t.Errorf(".env lacks %q:\n%s", want, dotenv)
		}
	}
	if cron := read("/etc/cron.d/layte-app_test"); !strings.Contains(cron, "* * * * * apptest cd "+dir+" && ( /usr/bin/php8.3 artisan schedule:run --quiet )") {
		t.Errorf("scheduler:\n%s", cron)
	}
	if v := read("/etc/nginx/sites-enabled/layte-app.test.conf"); !strings.Contains(v, "root "+dir+"/public;") {
		t.Errorf("vhost:\n%s", v)
	}

	// The password is only in .env: not in a command, the audit log or the job.
	for _, cmd := range fr.CallList() {
		if strings.Contains(cmd, dbPW) {
			t.Errorf("password in argv: %s", cmd)
		}
	}
	var leaks int
	env.st.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM audit_log WHERE args_json LIKE '%'||?||'%') + (SELECT COUNT(*) FROM jobs WHERE events_json||result_json LIKE '%'||?||'%')`, dbPW, dbPW).Scan(&leaks)
	if leaks != 0 {
		t.Error("password in the audit log or a job record")
	}

	// HTTPS on and off keeps APP_URL in step.
	_, body = c.do("POST", site+"/ssl", map[string]any{"email": "a@example.com"})
	if job := waitJob(t, c, body["job_id"].(string)); job["status"] != "succeeded" || !strings.Contains(read(dir+"/.env"), "APP_URL=https://app.test\n") {
		t.Errorf("after SSL: %v\n%s", job, read(dir+"/.env"))
	}
	_, body = c.do("DELETE", site+"/ssl", nil)
	if job := waitJob(t, c, body["job_id"].(string)); job["status"] != "succeeded" || !strings.Contains(read(dir+"/.env"), "APP_URL=http://app.test\n") {
		t.Errorf("after removing SSL: %v", job)
	}

	// PHP: an old version is refused; a newer one takes the scheduler along.
	if st, _ := c.do("POST", site+"/php", map[string]any{"version": "8.2"}); st != 400 {
		t.Errorf("switch to PHP 8.2: %d", st)
	}
	for _, d := range []string{"/etc/php/8.4/fpm/pool.d", "/usr/sbin", "/usr/bin"} {
		deps.FS.MkdirAll(d, 0o755)
	}
	deps.FS.WriteFileAtomic("/usr/sbin/php-fpm8.4", nil, 0o755)
	deps.FS.WriteFileAtomic("/usr/bin/php8.4", nil, 0o755)
	st, body = c.do("POST", site+"/php", map[string]any{"version": "8.4"})
	if st != 202 {
		t.Fatalf("switch to PHP 8.4: %d %v", st, body)
	}
	waitJob(t, c, body["job_id"].(string))
	if cron := read("/etc/cron.d/layte-app_test"); !strings.Contains(cron, "( /usr/bin/php8.4 artisan schedule:run") {
		t.Errorf("scheduler after the switch:\n%s", cron)
	}
}

func TestLaravelRollsBack(t *testing.T) {
	for _, failing := range []string{"create-project", "artisan --no-ansi --no-interaction migrate"} {
		_, c, deps := siteEnv(t)
		fr := deps.Runner.(*system.FakeRunner)
		orig := fr.Handle
		fr.Handle = func(cmd system.Cmd) (system.Result, error) {
			if strings.Contains(cmd.String(), failing) {
				return system.Result{Stderr: []byte("it broke")}, &system.ExitError{Bin: cmd.Bin, ExitCode: 1}
			}
			return orig(cmd)
		}
		_, body := c.do("POST", "/api/v1/sites", map[string]any{"domain": "app.test", "kind": "laravel", "php_version": "8.3"})
		job := waitJob(t, c, body["job_id"].(string))
		if msg, _ := job["error"].(string); job["status"] != "failed" || !strings.Contains(msg, "it broke") || !strings.Contains(msg, "rolled back") {
			t.Fatalf("%s: job %v", failing, job)
		}
		for _, p := range []string{"/home/apptest", "/etc/cron.d/layte-app_test", "/etc/nginx/sites-available/layte-app.test.conf", "/etc/php/8.3/fpm/pool.d/layte-app.test.conf"} {
			if exists(t, deps.FS, p) {
				t.Errorf("%s: %s left behind", failing, p)
			}
		}
		if _, list := c.do("GET", "/api/v1/sites", nil); len(list["sites"].([]any)) != 0 {
			t.Errorf("%s: site row left", failing)
		}
	}
}

// A site login adds a Laravel subdomain: it shares the main site's user and
// leaves the main site alone.
func TestLaravelSubdomainOfSiteLogin(t *testing.T) {
	env, admin, deps := siteEnv(t)
	_, body := admin.do("POST", "/api/v1/sites", map[string]any{"domain": "client.test", "php_version": "8.3"})
	if job := waitJob(t, admin, body["job_id"].(string)); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	user := env.siteUser(t, "client", int64(body["site_id"].(float64)))
	st, body := user.do("POST", "/api/v1/sites", map[string]any{"domain": "app.client.test", "kind": "laravel", "php_version": "8.3"})
	if st != 202 {
		t.Fatalf("create: %d %v", st, body)
	}
	if job := waitJob(t, user, body["job_id"].(string)); job["status"] != "succeeded" {
		t.Fatal(job)
	}
	for _, p := range []string{"/home/clienttest/app.client.test/artisan", "/home/clienttest/client.test/public/index.html"} {
		if !exists(t, deps.FS, p) {
			t.Errorf("missing %s", p)
		}
	}
}

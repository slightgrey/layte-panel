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
	"github.com/slightgrey/layte-panel/internal/system"
)

func TestLaravelSiteLifecycle(t *testing.T) {
	const domain, user = "laravel-it.test", "laravelittest"
	const dir = "/home/" + user + "/" + domain
	e := setup(t)
	ctx := context.Background()
	before := foreignChecksums(t)
	versions := phpVersions(t)
	php := versions[len(versions)-1]

	jobID, siteID, err := e.svc.Create(ctx, e.actor, sites.CreateRequest{Domain: domain, Kind: "laravel", PHPVersion: php})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		site, err := e.st.SiteByID(ctx, siteID)
		if err != nil {
			return
		}
		job, err := e.svc.Delete(ctx, e.actor, site, sites.DeleteRequest{ConfirmDomain: domain, RemoveFiles: true, DropDB: true})
		if err != nil {
			t.Fatal(err)
		}
		e.wait(t, job)
		for _, p := range []string{"/home/" + user, "/etc/cron.d/layte-laravel-it_test", "/etc/nginx/sites-enabled/layte-" + domain + ".conf"} {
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

	// The welcome page starts a session, which is kept in the MySQL database.
	if body := get(t, domain); !strings.HasPrefix(body, "200") || !strings.Contains(body, "laravel.com") {
		t.Errorf("home page:\n%.800s", body)
	}
	for path, want := range map[string]string{"/up": "200", "/no-such-page": "404", "/livewire/none.js": "404", "/.env": "403"} {
		if st := status(t, domain, path); st != want {
			t.Errorf("GET %s = %s, want %s", path, st, want)
		}
	}

	fi, err := os.Stat(dir + "/.env")
	if err != nil {
		t.Fatal(err)
	}
	if owner, _ := system.Owner(fi); fi.Mode().Perm() != 0o600 || owner.UID == 0 {
		t.Errorf(".env: mode %v, uid %d", fi.Mode().Perm(), owner.UID)
	}
	pkgs, _ := filepath.Glob(dir + "/vendor/*/*/composer.json")
	t.Logf("%d packages", len(pkgs))
	// (nginx itself owns its two logs.)
	if out, _ := exec.Command("find", dir, "-user", "root", "-not", "-path", dir+"/logs/*").Output(); len(out) != 0 {
		t.Errorf("owned by root:\n%s", out)
	}
	// Exactly what cron runs, as the site's user.
	cron, err := os.ReadFile("/etc/cron.d/layte-laravel-it_test")
	if err != nil || !strings.Contains(string(cron), "* * * * * "+user+" ") {
		t.Fatalf("scheduler: %v\n%s", err, cron)
	}
	run := func(args ...string) string {
		cmd := exec.Command("/usr/sbin/runuser", append([]string{"-u", user, "--", "/usr/bin/php" + php, "artisan"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("artisan %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	if out := run("schedule:run", "--quiet"); out != "" {
		t.Errorf("schedule:run is not quiet:\n%s", out)
	}
	if out := run("migrate:status"); !strings.Contains(out, "Ran") || strings.Contains(out, "Pending") {
		t.Errorf("migrations:\n%s", out)
	}
	if out := run("about"); !strings.Contains(out, "production") || !strings.Contains(out, "mysql") {
		t.Errorf("about:\n%s", out)
	}
}

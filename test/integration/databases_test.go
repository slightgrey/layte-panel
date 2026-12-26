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
)

// TestSwitchDatabase: a WordPress site moves to a copy of its database, gets a
// new password there, and the old database is dropped. A second database's
// user reaches that database only, whatever _ in its name would match.
func TestSwitchDatabase(t *testing.T) {
	const domain = "dbswap.test"
	e := setup(t)
	ctx := context.Background()
	versions := phpVersions(t)
	site := newSite(t, e, sites.CreateRequest{Domain: domain, PHPVersion: versions[len(versions)-1],
		WordPress: &sites.WordPressFields{Title: "Swap me", AdminUser: "itadmin", AdminEmail: "it@example.com"}})
	old, next := site.DBName, site.DBName+"_copy"
	wpConfig := "/home/" + site.SystemUser + "/" + domain + "/public/wp-config.php"

	pw, err := e.svc.CreateDatabase(ctx, e.actor, next, site.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	sql := func(user, password, query string) (string, error) {
		cmd := exec.Command("/usr/bin/mysql", "-N", "-u", user, "-e", query)
		cmd.Env = append(os.Environ(), "MYSQL_PWD="+password)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// The name with its _ replaced: what an unescaped GRANT would cover too.
	lookalike := strings.Replace(next, "_", "x", 1)
	if out, err := exec.Command("/usr/bin/mysql", "-e", "CREATE DATABASE "+lookalike+"; CREATE TABLE "+lookalike+".t (a INT)").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Cleanup(func() { exec.Command("/usr/bin/mysql", "-e", "DROP DATABASE "+lookalike).Run() })
	if out, err := sql(next, pw, "SELECT COUNT(*) FROM "+lookalike+".t"); err == nil {
		t.Errorf("%s's user reads %s: %s", next, lookalike, out)
	}
	if out, err := sql(next, pw, "CREATE TABLE "+next+".t (a INT); DROP TABLE "+next+".t"); err != nil {
		t.Errorf("%s's user can't use its own database: %s", next, out)
	}

	// Copy the data over, then point wp-config.php at the copy.
	job, err := e.svc.ExportDatabase(ctx, e.actor, old)
	if err != nil {
		t.Fatal(err)
	}
	e.wait(t, job)
	dumps, _ := filepath.Glob("/home/" + site.SystemUser + "/" + domain + "/tmp/" + old + "-*.sql")
	if len(dumps) != 1 {
		t.Fatalf("dumps: %v", dumps)
	}
	if job, err = e.svc.ImportDatabase(ctx, e.actor, next, "tmp/"+filepath.Base(dumps[0]), next); err != nil {
		t.Fatal(err)
	}
	e.wait(t, job)
	src, err := os.ReadFile(wpConfig)
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(src), "'DB_PASSWORD', '") + len("'DB_PASSWORD', '")
	oldPW, _, _ := strings.Cut(string(src[i:]), "'")
	writeAs(t, site.SystemUser, wpConfig, strings.NewReplacer("'"+old+"'", "'"+next+"'", oldPW, pw).Replace(string(src)))
	// Marks the copy, so the page shows which one is used.
	if out, err := sql(next, pw, "UPDATE "+next+".wp_options SET option_value='From the copy' WHERE option_name='blogname'"); err != nil {
		t.Fatal(out)
	}
	if body := getPath(t, domain, "/"); !strings.Contains(body, "From the copy") {
		t.Errorf("the site doesn't use the copy: %.300s", body)
	}

	tab, err := e.svc.SiteDatabases(ctx, e.actor, site, nil)
	if err != nil || len(tab.Databases) != 2 {
		t.Fatalf("tab: %v %+v", err, tab)
	}
	for _, d := range tab.Databases {
		if d.InUse != (d.Name == next) || d.CanDrop != (d.Name == old) {
			t.Errorf("tab: %+v", d)
		}
	}
	if err := e.svc.DropDatabase(ctx, e.actor, next, next); err == nil {
		t.Fatal("dropped the database the site uses")
	}
	// The copy is the one wp-config.php names now: both change together.
	if _, err := e.svc.ResetDBPassword(ctx, e.actor, next); err != nil {
		t.Errorf("new password: %v", err)
	}
	if err := e.svc.DropDatabase(ctx, e.actor, old, old); err != nil {
		t.Errorf("drop the old one: %v", err)
	}
	if body := getPath(t, domain, "/"); !strings.Contains(body, "From the copy") {
		t.Errorf("the site after that: %.300s", body)
	}
	if got, _ := e.st.SiteByID(ctx, site.ID); got.DBName != next {
		t.Errorf("the site's database is recorded as %q", got.DBName)
	}
}

package api

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/system"
)

// siteDBs is a site's Database tab: the whole answer and its rows by name.
func siteDBs(t *testing.T, c *client, siteID int64) (map[string]any, map[string]map[string]any) {
	t.Helper()
	st, body := c.do("GET", fmt.Sprintf("/api/v1/sites/%d/databases", siteID), nil)
	if st != 200 {
		t.Fatalf("site databases: %d %v", st, body)
	}
	rows := map[string]map[string]any{}
	for _, x := range body["databases"].([]any) {
		d := x.(map[string]any)
		rows[d["name"].(string)] = d
	}
	return body, rows
}

func newWPSite(t *testing.T, c *client, domain string) int64 {
	t.Helper()
	st, b := c.do("POST", "/api/v1/sites", map[string]any{"domain": domain, "php_version": "8.3",
		"wordpress": map[string]string{"title": "WP", "admin_user": "owner", "admin_email": "o@example.com"}})
	if st != 202 {
		t.Fatalf("create %s: %d %v", domain, st, b)
	}
	if job := waitJob(t, c, b["job_id"].(string)); job["status"] != "succeeded" {
		t.Fatalf("create %s: %v", domain, job)
	}
	return int64(b["site_id"].(float64))
}

// A site login creates databases for its own sites, up to one per allowed
// site plus three; admins have no limit.
func TestSiteLoginDatabaseLimit(t *testing.T) {
	env, admin, _ := siteEnv(t)
	mainID := newWPSite(t, admin, "acme.test")
	otherID := int64(createSite(t, admin, "other.test", "8.3"))
	c := env.siteUser(t, "acme", mainID)
	env.st.SetMaxSubdomains(context.Background(), mustUser(t, env, "acme"), 1) // 1 + 1 + 3 = 5 databases

	body, rows := siteDBs(t, c, mainID)
	if body["limit"] != 5.0 || body["used"] != 1.0 || body["name_prefix"] != "acmetest_" || len(rows) != 1 {
		t.Fatalf("site login's tab: %v", body)
	}
	if body, _ := siteDBs(t, admin, mainID); body["limit"] != 0.0 || body["name_prefix"] != "" {
		t.Errorf("admin's tab: %v", body)
	}

	create := func(c *client, name string, site int64) (int, map[string]any) {
		return c.do("POST", "/api/v1/databases", map[string]any{"name": name, "site_id": site})
	}
	for _, tc := range []struct {
		name string
		site int64
		code int
	}{
		{"acmetest_x", otherID, 404}, // someone else's site
		{"acmetest_x", 0, 404},       // no site
		{"othertest_x", mainID, 400}, // another login's names
		{"acmetest_", mainID, 400},
		{"acmetest_x;y", mainID, 400},
	} {
		if st, body := create(c, tc.name, tc.site); st != tc.code {
			t.Errorf("create %q for site %d: %d %v, want %d", tc.name, tc.site, st, body, tc.code)
		}
	}
	for i := range 3 {
		if st, body := create(c, fmt.Sprintf("acmetest_extra%d", i), mainID); st != 201 {
			t.Fatalf("extra %d: %d %v", i, st, body)
		}
	}
	// The room kept for the allowed subdomain is still there.
	blogID := newWPSite(t, c, "blog.acme.test")
	if body, _ := siteDBs(t, c, blogID); body["used"] != 5.0 {
		t.Errorf("used: %v", body)
	}
	if st, body := create(c, "acmetest_more", mainID); st != 409 || errCode(body) != "limit_reached" {
		t.Errorf("over the limit: %d %v", st, body)
	}
	if st, body := create(admin, "acme_by_admin", mainID); st != 201 {
		t.Errorf("admin past the login's limit: %d %v", st, body)
	}

	// Deleting the subdomain but keeping its database moves it to the main
	// site: still seen, still counted.
	st, b := c.do("DELETE", fmt.Sprintf("/api/v1/sites/%d", blogID), map[string]any{"confirm_domain": "blog.acme.test", "remove_files": true})
	if st != 202 {
		t.Fatalf("delete: %d %v", st, b)
	}
	waitJob(t, c, b["job_id"].(string))
	body, rows = siteDBs(t, c, mainID)
	if rows["acmetest_blog"] == nil || body["used"] != 6.0 {
		t.Errorf("kept database: %v", body)
	}
	// A new site with a database is held to the limit too.
	if st, body := c.do("POST", "/api/v1/sites", map[string]any{"domain": "shop.acme.test", "php_version": "8.3", "create_db": true}); st != 409 || errCode(body) != "limit_reached" {
		t.Errorf("site with a database over the limit: %d %v", st, body)
	}
	if st, _ := c.do("DELETE", "/api/v1/databases/othertest", map[string]string{"confirm": "othertest"}); st != 404 {
		t.Errorf("drop a stranger's database: %d", st)
	}
}

// Switching a WordPress site to a second database and back out of the first.
func TestSwitchSiteDatabase(t *testing.T) {
	env, admin, deps := siteEnv(t)
	siteID := newWPSite(t, admin, "swap.test")
	c := env.siteUser(t, "swap", siteID)
	cfg := "/home/swaptest/swap.test/public/wp-config.php"
	use := func(db, extra string) {
		deps.FS.WriteFileAtomic(cfg, []byte(fmt.Sprintf("<?php\n%sdefine( 'DB_NAME', '%s' );\ndefine( 'DB_USER', '%s' );\ndefine( 'DB_PASSWORD', 'OLDpassword123456789012345' );\n", extra, db, db)), 0o640)
	}
	drop := func(name string) (int, map[string]any) {
		return c.do("DELETE", "/api/v1/databases/"+name, map[string]string{"confirm": name})
	}
	use("swaptest", "")
	if st, body := c.do("POST", "/api/v1/databases", map[string]any{"name": "swaptest_new", "site_id": siteID}); st != 201 {
		t.Fatalf("create: %d %v", st, body)
	}
	// _ is a wildcard in GRANT: the rights must be on this database only.
	var granted bool
	for _, cmd := range deps.Runner.(*system.FakeRunner).Cmds {
		granted = granted || strings.Contains(string(cmd.Stdin), "ON `swaptest\\_new`.* TO 'swaptest_new'")
	}
	if !granted {
		t.Error("database name not escaped in GRANT")
	}

	_, rows := siteDBs(t, c, siteID)
	if a, b := rows["swaptest"], rows["swaptest_new"]; a["in_use"] != true || a["can_drop"] != false || a["wordpress"] != true ||
		b["in_use"] != false || b["can_drop"] != true || b["wordpress"] == true {
		t.Errorf("before the switch: %v", rows)
	}
	if st, body := drop("swaptest"); st != 409 || errCode(body) != "db_in_use" {
		t.Errorf("drop the database in use: %d %v", st, body)
	}
	// The spare one's password is its own: wp-config.php stays as it is.
	before, _ := deps.FS.ReadFile(cfg)
	if st, body := c.do("POST", "/api/v1/databases/swaptest_new/password", nil); st != 200 {
		t.Errorf("reset the spare's password: %d %v", st, body)
	}
	if after, _ := deps.FS.ReadFile(cfg); string(after) != string(before) {
		t.Error("wp-config.php changed")
	}

	// Switched, with the old name still there as a comment: not dropped yet.
	use("swaptest_new", "// define( 'DB_NAME', 'swaptest' );\n")
	_, rows = siteDBs(t, c, siteID)
	if rows["swaptest"]["in_use"] != false || rows["swaptest_new"]["in_use"] != true {
		t.Errorf("after the switch: %v", rows)
	}
	if st, body := drop("swaptest"); st != 409 || errCode(body) != "db_in_use" {
		t.Errorf("drop a database the config still names: %d %v", st, body)
	}
	use("swaptest_new", "")
	if st, body := drop("swaptest"); st != 204 {
		t.Fatalf("drop the old one: %d %v", st, body)
	}
	if site, _ := env.st.SiteByID(context.Background(), siteID); site.DBName != "swaptest_new" || site.DBUser != "swaptest_new" {
		t.Errorf("the site's own database is now %q (%q)", site.DBName, site.DBUser)
	}
	if st, _ := drop("swaptest_new"); st != 409 {
		t.Errorf("drop the new one: %d", st)
	}
}

// A database another site of the same login uses isn't dropped either.
func TestDropDatabaseUsedBySibling(t *testing.T) {
	env, admin, deps := siteEnv(t)
	mainID := newWPSite(t, admin, "fam.test")
	c := env.siteUser(t, "fam", mainID)
	newWPSite(t, c, "blog.fam.test")
	c.do("POST", "/api/v1/databases", map[string]any{"name": "famtest_shared", "site_id": mainID})
	deps.FS.WriteFileAtomic("/home/famtest/blog.fam.test/public/wp-config.php", []byte("<?php define( 'DB_NAME', 'famtest_shared' );"), 0o640)
	st, body := c.do("DELETE", "/api/v1/databases/famtest_shared", map[string]string{"confirm": "famtest_shared"})
	if st != 409 || !strings.Contains(fmt.Sprint(body), "blog.fam.test") {
		t.Errorf("drop: %d %v", st, body)
	}
}

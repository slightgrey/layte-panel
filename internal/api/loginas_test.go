package api

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/store"
)

// loginAs creates the site login "client" and an admin viewing as it.
func loginAs(t *testing.T, e *testEnv, siteID int64) (admin *client, userID int64) {
	t.Helper()
	e.siteUser(t, "client", siteID)
	u, err := e.st.UserByUsername(context.Background(), "client")
	if err != nil {
		t.Fatal(err)
	}
	c := e.loggedIn(t)
	st, body := c.do("POST", fmt.Sprintf("/api/v1/users/%d/login-as", u.ID), nil)
	if st != 200 || body["acting_admin"] != "admin" || body["user"].(map[string]any)["username"] != "client" {
		t.Fatalf("login as: %d %v", st, body)
	}
	return c, u.ID
}

func TestLoginAsAndSwitchBack(t *testing.T) {
	e := newTestEnv(t)
	main, _, other := accountSites(t, e)
	c, _ := loginAs(t, e, main)

	if _, body := c.do("GET", "/api/v1/auth/me", nil); body["acting_admin"] != "admin" || body["user"].(map[string]any)["role"] != "site" {
		t.Errorf("me while viewing: %v", body)
	}
	if _, body := c.do("GET", "/api/v1/sites", nil); len(body["sites"].([]any)) != 2 {
		t.Errorf("sees %d sites, want the login's 2", len(body["sites"].([]any)))
	}

	// Exactly the login's rights: every route that refuses the login refuses the admin.
	fill := func(p string, site int64) string {
		_, p, _ = strings.Cut(p, " ")
		return regexp.MustCompile(`\{\w+\}`).ReplaceAllString(strings.ReplaceAll(p, "{id}", fmt.Sprint(site)), "x")
	}
	for _, r := range routes(t) {
		method, _, _ := strings.Cut(r.pattern, " ")
		switch {
		case slices.Contains(adminOnly, r.wrapper):
			if st, body := c.do(method, fill(r.pattern, main), map[string]any{}); st != 403 || errCode(body) != "forbidden" {
				t.Errorf("viewing as client: %s = %d %v, want 403 forbidden", r.pattern, st, body)
			}
		case r.wrapper == "siteAuthed" || r.wrapper == "readSite":
			if st, _ := c.do(method, fill(r.pattern, other), map[string]any{}); st != 404 {
				t.Errorf("viewing as client, stranger's site: %s = %d, want 404", r.pattern, st)
			}
		}
	}

	st, body := c.do("POST", "/api/v1/auth/switch-back", nil)
	if st != 200 || body["acting_admin"] != nil || body["user"].(map[string]any)["role"] != "admin" {
		t.Fatalf("switch back: %d %v", st, body)
	}
	if st, _ := c.do("GET", "/api/v1/users", nil); st != 200 {
		t.Errorf("admin page after switching back: %d", st)
	}
	if st, body := c.do("POST", "/api/v1/auth/switch-back", nil); st != 409 || errCode(body) != "not_viewing_as" {
		t.Errorf("switch back twice: %d %v", st, body)
	}
}

func TestLoginAsRefused(t *testing.T) {
	e := newTestEnv(t)
	main, _, _ := accountSites(t, e)
	ctx := context.Background()
	admin2, err := e.st.CreateUser(ctx, "admin2", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := e.loggedIn(t)
	if st, body := c.do("POST", fmt.Sprintf("/api/v1/users/%d/login-as", admin2), nil); st != 409 || errCode(body) != "admin_account" {
		t.Errorf("login as another admin: %d %v", st, body)
	}
	if st, _ := c.do("POST", "/api/v1/users/999/login-as", nil); st != 404 {
		t.Errorf("login as nobody: %d", st)
	}
	user := e.siteUser(t, "client", main)
	if st, _ := user.do("POST", fmt.Sprintf("/api/v1/users/%d/login-as", admin2), nil); st != 403 {
		t.Errorf("a site login uses login-as: %d, want 403", st)
	}
	if st, _ := user.do("POST", "/api/v1/auth/switch-back", nil); st != 409 {
		t.Errorf("a site login switches back: %d, want 409", st)
	}
}

// The user's own account settings stay theirs.
func TestLoginAsOwnAccount(t *testing.T) {
	e := newTestEnv(t)
	main, _, _ := accountSites(t, e)
	c, id := loginAs(t, e, main)
	before, _ := e.st.UserByID(context.Background(), id)
	n := 0
	for _, r := range routes(t) {
		if r.wrapper != "ownAccount" && r.wrapper != "limitedOwnAccount" {
			continue
		}
		n++
		method, p, _ := strings.Cut(r.pattern, " ")
		if st, body := c.do(method, strings.ReplaceAll(p, "{id}", "x"), map[string]any{}); st != 403 || errCode(body) != "viewing_as" {
			t.Errorf("%s while viewing = %d %v, want 403 viewing_as", r.pattern, st, body)
		}
	}
	if n < 6 {
		t.Errorf("only %d own-account routes checked", n)
	}
	after, _ := e.st.UserByID(context.Background(), id)
	if after.PasswordHash != before.PasswordHash || after.DisplayName != before.DisplayName {
		t.Error("the user's account changed")
	}
}

// A tab from before a switch must not act under the other identity.
func TestLoginAsOldTab(t *testing.T) {
	e := newTestEnv(t)
	main, _, _ := accountSites(t, e)
	e.siteUser(t, "client", main)
	u, _ := e.st.UserByUsername(context.Background(), "client")
	c := e.loggedIn(t)
	adminTab := c.csrf
	c.do("POST", fmt.Sprintf("/api/v1/users/%d/login-as", u.ID), nil)
	viewTab := c.csrf

	c.csrf = adminTab
	if st, body := c.do("POST", "/api/v1/auth/switch-back", nil); st != 403 || errCode(body) != "csrf" {
		t.Errorf("old admin tab: %d %v, want 403 csrf", st, body)
	}
	c.csrf = viewTab
	c.do("POST", "/api/v1/auth/switch-back", nil)
	c.csrf = viewTab
	if st, body := c.do("POST", "/api/v1/sites", map[string]any{}); st != 403 || errCode(body) != "csrf" {
		t.Errorf("old viewing tab: %d %v, want 403 csrf", st, body)
	}
}

// Deleting the login (here by deleting its site, which cascades) ends the
// view, and the tab that still shows it can't act as the admin.
func TestLoginAsUserDeleted(t *testing.T) {
	e := newTestEnv(t)
	ctx := context.Background()
	id, err := e.st.CreateSite(ctx, store.Site{Domain: "gone.com", SystemUser: "gone", Managed: true, Source: "created", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ := loginAs(t, e, id)
	if err := e.st.DeleteSite(ctx, id); err != nil {
		t.Fatal(err)
	}
	if st, body := c.do("POST", "/api/v1/sites/scan", nil); st != 403 || errCode(body) != "csrf" {
		t.Errorf("stale tab after the login was deleted: %d %v, want 403 csrf", st, body)
	}
	if st, body := c.do("GET", "/api/v1/auth/me", nil); st != 200 || body["acting_admin"] != nil || body["user"].(map[string]any)["role"] != "admin" {
		t.Errorf("me after the login was deleted: %d %v", st, body)
	}
}

// An admin who is no longer one can't keep viewing others.
func TestLoginAsAdminDemoted(t *testing.T) {
	e := newTestEnv(t)
	main, _, other := accountSites(t, e)
	ctx := context.Background()
	c, _ := loginAs(t, e, main)
	if _, err := e.st.DB.ExecContext(ctx, `UPDATE users SET role = 'site', site_id = ? WHERE username = 'admin'`, other); err != nil {
		t.Fatal(err)
	}
	if _, body := c.do("GET", "/api/v1/auth/me", nil); body["acting_admin"] != nil || body["user"].(map[string]any)["username"] != "admin" {
		t.Errorf("a demoted admin still views as: %v", body)
	}
}

// recordingAgent notes who calls are made for.
type recordingAgent struct{ actors []agent.Actor }

func (a *recordingAgent) Call(_ context.Context, _ string, actor agent.Actor, _, _ any) error {
	a.actors = append(a.actors, actor)
	return nil
}

func TestLoginAsAudit(t *testing.T) {
	ag := &recordingAgent{}
	e := newTestEnvWithAgent(t, ag)
	main, _, _ := accountSites(t, e)
	c, id := loginAs(t, e, main)
	ag.actors = nil
	c.do("GET", "/api/v1/php/versions", nil)
	if want := (agent.Actor{UserID: id, Username: "client", Admin: "admin"}); len(ag.actors) != 1 || ag.actors[0] != want {
		t.Errorf("agent called for %+v, want %+v", ag.actors, want)
	}
	c.do("POST", "/api/v1/auth/switch-back", nil)

	rows, err := e.st.DB.Query(`SELECT username, admin, action FROM audit_log WHERE action IN ('user.login_as', 'user.switch_back') ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var u, a, act string
		rows.Scan(&u, &a, &act)
		got = append(got, u+"/"+a+"/"+act)
	}
	if want := []string{"admin//user.login_as", "client/admin/user.switch_back"}; !slices.Equal(got, want) {
		t.Errorf("audit = %v, want %v", got, want)
	}
}

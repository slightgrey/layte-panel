package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/sites"
	"github.com/slightgrey/layte-panel/internal/store"
)

// flakyAgent refuses some calls, as a broken site or a stopped agent would.
type flakyAgent struct {
	AgentCaller
	down   bool
	broken string // domain whose vhost can't be written
	writes []string
}

func (f *flakyAgent) Call(ctx context.Context, action string, actor agent.Actor, params, out any) error {
	if f.down {
		return errors.New("dial agent.sock: connection refused")
	}
	if p, ok := params.(actions.SiteConfigParams); ok && action == "nginx.vhost_write" {
		f.writes = append(f.writes, p.Domain)
		if p.Domain == f.broken {
			return errors.New("nginx -t failed")
		}
	}
	return f.AgentCaller.Call(ctx, action, actor, params, out)
}

func TestRefreshVhosts(t *testing.T) {
	ag, deps := devAgent(t)
	env := newTestEnvWithAgent(t, ag)
	c := env.loggedIn(t)
	ctx := context.Background()
	c.do("POST", "/api/v1/sites/scan", nil) // imported sites: never touched
	const old = "# Managed by Layte Panel — do not edit by hand (site: x)\nserver { access_log /home/x/logs/access.log; }\n"
	vhost := func(domain string) string { return "/etc/nginx/sites-available/layte-" + domain + ".conf" }
	for _, domain := range []string{"one.test", "two.test"} {
		_, b := c.do("POST", "/api/v1/sites", map[string]any{"domain": domain, "php_version": "8.3"})
		waitJob(t, c, b["job_id"].(string))
		if err := deps.FS.WriteFileAtomic(vhost(domain), []byte(old), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	updated := func(domain string) bool {
		b, _ := deps.FS.ReadFile(vhost(domain))
		return strings.Contains(string(b), "/var/log/nginx/layte-"+domain+".access.log")
	}
	marker := func() string { v, _ := env.st.Setting(ctx, store.SettingVhostVersion); return v }

	fa := &flakyAgent{AgentCaller: ag, down: true}
	svc := &sites.Service{Store: env.st, Agent: fa, Jobs: env.jobs}

	svc.RefreshVhosts(ctx, 2, time.Millisecond)
	if marker() != "" || updated("one.test") {
		t.Fatal("marked as done without the agent")
	}

	// One site fails: the other is updated, and the next pass tries again.
	fa.down, fa.broken = false, "one.test"
	svc.RefreshVhosts(ctx, 1, time.Millisecond)
	if updated("one.test") || !updated("two.test") || marker() != "" {
		t.Errorf("one=%v two=%v marker=%q", updated("one.test"), updated("two.test"), marker())
	}

	fa.broken, fa.writes = "", nil
	svc.RefreshVhosts(ctx, 1, time.Millisecond)
	if !updated("one.test") || !updated("two.test") || marker() != "1" {
		t.Errorf("one=%v two=%v marker=%q", updated("one.test"), updated("two.test"), marker())
	}
	if len(fa.writes) != 2 {
		t.Errorf("wrote %v, want only the two Layte sites", fa.writes)
	}

	// Done once: later starts leave the files alone.
	fa.writes = nil
	svc.RefreshVhosts(ctx, 1, time.Millisecond)
	if len(fa.writes) != 0 {
		t.Errorf("wrote %v again", fa.writes)
	}
}

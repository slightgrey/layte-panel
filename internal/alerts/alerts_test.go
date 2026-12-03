package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/auth"
	"github.com/slightgrey/layte-panel/internal/mail"
	"github.com/slightgrey/layte-panel/internal/store"
)

// fakeAgent answers the four read-only actions from its fields.
type fakeAgent struct {
	services []actions.Service
	info     actions.SystemInfo
	certs    []actions.Certificate
	updates  actions.Updates
	down     bool // socket unreachable
}

func (f *fakeAgent) Call(_ context.Context, action string, _ agent.Actor, _, out any) error {
	if f.down {
		return errors.New("dial unix /run/layte/agent.sock: connect: no such file or directory")
	}
	var v any
	switch action {
	case "services.status":
		v = f.services
	case "system.info":
		v = f.info
	case "ssl.list":
		v = f.certs
	case "updates.pending":
		v = f.updates
	default:
		return agent.Errorf(agent.CodeUnknownAction, "%s", action)
	}
	b, _ := json.Marshal(v)
	return json.Unmarshal(b, out)
}

type fakeSender struct{ sent []mail.Message }

func (f *fakeSender) Send(_ context.Context, m mail.Message) error {
	f.sent = append(f.sent, m)
	return nil
}

type env struct {
	c    *Checker
	ag   *fakeAgent
	out  *fakeSender
	now  time.Time
	st   *store.Store
	sets store.AlertSettings
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	kr, err := auth.LoadOrCreateKey(filepath.Join(t.TempDir(), "k"))
	if err != nil {
		t.Fatal(err)
	}
	e := &env{
		ag:  &fakeAgent{info: actions.SystemInfo{Disks: []actions.Disk{{Path: "/", Total: 100 << 30, Used: 40 << 30, Free: 60 << 30}}}},
		out: &fakeSender{},
		now: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
		st:  st,
	}
	e.ag.services = []actions.Service{
		{Name: "nginx", Installed: true, Active: "active", Sub: "running", Enabled: "enabled"},
		{Name: "mariadb", Installed: false},
		{Name: "php8.3-fpm", Installed: true, Active: "active", Sub: "running", Enabled: "enabled"},
	}
	pw, _ := Seal(kr, "re_key", AADResendKey)
	e.sets, _ = st.AlertSettings(ctx)
	e.sets.Enabled, e.sets.Provider, e.sets.ResendKeyEnc = true, mail.ProviderResend, pw
	e.sets.From, e.sets.To = "alerts@example.com", []string{"me@example.com"}
	if err := st.SetAlertSettings(ctx, e.sets); err != nil {
		t.Fatal(err)
	}
	e.c = &Checker{
		Store: st, Keyring: kr, Agent: e.ag, Hostname: "vps1",
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return e.now },
		Sender: func(c mail.Config) (mail.Sender, error) {
			if c.APIKey != "re_key" {
				t.Errorf("api key not decrypted: %q", c.APIKey)
			}
			return e.out, nil
		},
	}
	return e
}

// tick advances the clock by d and runs one check; it returns the new emails.
func (e *env) tick(t *testing.T, d time.Duration) []mail.Message {
	t.Helper()
	e.now = e.now.Add(d)
	before := len(e.out.sent)
	if err := e.c.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	return e.out.sent[before:]
}

func TestAllGoodSendsNothing(t *testing.T) {
	e := newEnv(t)
	if got := e.tick(t, 0); len(got) != 0 {
		t.Fatalf("sent %d emails: %+v", len(got), got)
	}
}

func TestDisabledSendsNothing(t *testing.T) {
	e := newEnv(t)
	e.sets.Enabled = false
	e.st.SetAlertSettings(context.Background(), e.sets)
	e.ag.services[0].Active = "failed"
	for range 3 {
		if got := e.tick(t, 5*time.Minute); len(got) != 0 {
			t.Fatal("sent while disabled")
		}
	}
}

func TestServiceDownDebounceReminderRecovery(t *testing.T) {
	e := newEnv(t)
	e.tick(t, 0)
	e.ag.services[0].Active, e.ag.services[0].Sub = "failed", "failed"

	if got := e.tick(t, 5*time.Minute); len(got) != 0 {
		t.Fatal("emailed after one failed check")
	}
	got := e.tick(t, 5*time.Minute)
	if len(got) != 1 || got[0].Subject != "[Layte] vps1: nginx is failed" {
		t.Fatalf("second failed check: %+v", got)
	}
	if !strings.Contains(got[0].Text, "New problems:") || got[0].To[0] != "me@example.com" || got[0].From != "alerts@example.com" {
		t.Errorf("email: %+v", got[0])
	}
	if got := e.tick(t, 5*time.Minute); len(got) != 0 {
		t.Fatal("repeated within a day")
	}
	got = e.tick(t, 24*time.Hour)
	if len(got) != 1 || !strings.Contains(got[0].Text, "Still not fixed:") {
		t.Fatalf("daily reminder: %+v", got)
	}

	e.ag.services[0].Active, e.ag.services[0].Sub = "active", "running"
	got = e.tick(t, 5*time.Minute)
	if len(got) != 1 || !strings.Contains(got[0].Subject, "resolved: nginx is running again") {
		t.Fatalf("recovery: %+v", got)
	}
	if got := e.tick(t, 5*time.Minute); len(got) != 0 {
		t.Fatal("recovery repeated")
	}
}

func TestServiceBlipNoEmail(t *testing.T) {
	e := newEnv(t)
	e.ag.services[0].Active = "activating"
	e.tick(t, 0)
	e.ag.services[0].Active = "active"
	if got := e.tick(t, 5*time.Minute); len(got) != 0 {
		t.Fatalf("emailed for a one-check blip: %+v", got)
	}
}

func TestDisabledServiceIgnored(t *testing.T) {
	e := newEnv(t)
	e.ag.services = append(e.ag.services, actions.Service{Name: "ufw", Installed: true, Active: "inactive", Enabled: "disabled"})
	e.tick(t, 0)
	if got := e.tick(t, 5*time.Minute); len(got) != 0 {
		t.Fatalf("emailed for a disabled, stopped service: %+v", got)
	}
}

func TestAgentDownKeepsServiceStates(t *testing.T) {
	e := newEnv(t)
	e.ag.services[0].Active = "failed"
	e.tick(t, 0)
	e.tick(t, 5*time.Minute) // nginx alert sent
	e.ag.down = true
	e.tick(t, 5*time.Minute)
	got := e.tick(t, 5*time.Minute)
	if len(got) != 1 || !strings.Contains(got[0].Subject, "layte-agent is not responding") {
		t.Fatalf("agent down: %+v", got)
	}
	e.ag.down = false
	got = e.tick(t, 5*time.Minute)
	// nginx is still failed: it must not count as a new problem.
	if len(got) != 1 || !strings.Contains(got[0].Text, "layte-agent is responding again") || strings.Contains(got[0].Text, "New problems") {
		t.Fatalf("agent back: %+v", got)
	}
}

func TestDiskThreshold(t *testing.T) {
	e := newEnv(t)
	e.ag.info.Disks[0].Used, e.ag.info.Disks[0].Free = 92<<30, 8<<30
	got := e.tick(t, 0)
	if len(got) != 1 || got[0].Subject != "[Layte] vps1: disk / is 92% full" {
		t.Fatalf("disk: %+v", got)
	}
	e.ag.info.Disks[0].Used, e.ag.info.Disks[0].Free = 50<<30, 50<<30
	got = e.tick(t, 5*time.Minute)
	if len(got) != 1 || !strings.Contains(got[0].Subject, "resolved") {
		t.Fatalf("disk recovered: %+v", got)
	}
}

func TestSSLExpiringThenExpired(t *testing.T) {
	e := newEnv(t)
	e.ag.certs = []actions.Certificate{{Name: "layte-example.com", Domains: []string{"example.com"}, NotAfter: e.now.Add(10*24*time.Hour + time.Hour)}}
	got := e.tick(t, 0)
	if len(got) != 1 || got[0].Subject != "[Layte] vps1: certificate for example.com expires in 10 days" {
		t.Fatalf("expiring: %+v", got)
	}
	// SSL is checked hourly, so 5 minutes later nothing new is looked at.
	if got := e.tick(t, 5*time.Minute); len(got) != 0 {
		t.Fatal("ssl re-sent")
	}
	got = e.tick(t, 11*24*time.Hour)
	if len(got) != 1 || !strings.Contains(got[0].Subject, "has expired") {
		t.Fatalf("expired (got worse): %+v", got)
	}
	e.ag.certs[0].NotAfter = e.now.Add(89 * 24 * time.Hour)
	got = e.tick(t, time.Hour)
	if len(got) != 1 || !strings.Contains(got[0].Subject, "was renewed") {
		t.Fatalf("renewed: %+v", got)
	}
	e.ag.certs = nil
	if got := e.tick(t, time.Hour); len(got) != 0 {
		t.Fatalf("deleted cert: %+v", got)
	}
}

func TestSecurityUpdatesDaily(t *testing.T) {
	e := newEnv(t)
	e.ag.updates = actions.Updates{Security: 2, Packages: []actions.Package{
		{Name: "openssl", Version: "3.0.13-1", Security: true},
		{Name: "nginx", Version: "1.24", Security: true},
		{Name: "vim", Version: "9", Security: false},
	}}
	got := e.tick(t, 0)
	if len(got) != 1 || got[0].Subject != "[Layte] vps1: 2 security updates are waiting" ||
		!strings.Contains(got[0].Text, "nginx 1.24\n") || strings.Contains(got[0].Text, "vim") {
		t.Fatalf("updates: %+v", got)
	}
	if got := e.tick(t, 6*time.Hour); len(got) != 0 {
		t.Fatal("updates re-sent within a day")
	}
	if got := e.tick(t, 18*time.Hour); len(got) != 1 {
		t.Fatalf("daily digest: %+v", got)
	}
}

func TestBatchedIntoOneEmail(t *testing.T) {
	e := newEnv(t)
	e.ag.info.Disks[0].Used, e.ag.info.Disks[0].Free = 95<<30, 5<<30
	e.ag.updates = actions.Updates{Security: 1, Packages: []actions.Package{{Name: "openssl", Security: true}}}
	got := e.tick(t, 0)
	if len(got) != 1 || got[0].Subject != "[Layte] vps1: 2 problems" {
		t.Fatalf("batched: %+v", got)
	}
}

func TestCheckOffForgetsState(t *testing.T) {
	e := newEnv(t)
	e.ag.info.Disks[0].Used, e.ag.info.Disks[0].Free = 95<<30, 5<<30
	e.tick(t, 0)
	e.sets.Disk = false
	e.st.SetAlertSettings(context.Background(), e.sets)
	e.tick(t, 5*time.Minute)
	states, _ := e.st.AlertStates(context.Background())
	if _, ok := states["disk:/"]; ok {
		t.Fatal("disk state kept after the check was turned off")
	}
}

type failSender struct{ n int }

func (f *failSender) Send(context.Context, mail.Message) error {
	f.n++
	return errors.New("connection refused")
}

func TestFailedSendRetries(t *testing.T) {
	e := newEnv(t)
	fs := &failSender{}
	e.c.Sender = func(mail.Config) (mail.Sender, error) { return fs, nil }
	e.ag.info.Disks[0].Used, e.ag.info.Disks[0].Free = 95<<30, 5<<30
	if err := e.c.Tick(context.Background()); err == nil {
		t.Fatal("send error not returned")
	}
	e.c.Sender = func(mail.Config) (mail.Sender, error) { return e.out, nil }
	if got := e.tick(t, 5*time.Minute); len(got) != 1 {
		t.Fatalf("not retried after a failed send: %+v", got)
	}
}

func TestSealOpen(t *testing.T) {
	kr, _ := auth.LoadOrCreateKey(filepath.Join(t.TempDir(), "k"))
	enc, err := Seal(kr, "hunter2", AADSMTPPassword)
	if err != nil || enc == "" || strings.Contains(enc, "hunter2") {
		t.Fatalf("seal: %q %v", enc, err)
	}
	if pt, err := Open(kr, enc, AADSMTPPassword); err != nil || pt != "hunter2" {
		t.Fatalf("open: %q %v", pt, err)
	}
	if _, err := Open(kr, enc, AADResendKey); err == nil {
		t.Fatal("opened with the wrong AAD")
	}
	if s, _ := Seal(kr, "", AADSMTPPassword); s != "" {
		t.Fatal("empty secret sealed")
	}
}

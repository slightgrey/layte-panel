// Package alerts watches the server from layte serve and emails the alert
// addresses when something breaks (a service stops, a disk fills up, a
// certificate is about to expire, security updates are waiting) and again
// when it recovers. It only uses read-only agent actions.
package alerts

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/auth"
	"github.com/slightgrey/layte-panel/internal/mail"
	"github.com/slightgrey/layte-panel/internal/sites"
	"github.com/slightgrey/layte-panel/internal/store"
)

// AgentCaller is the part of agent.Client the checker uses (tests pass a fake).
type AgentCaller interface {
	Call(ctx context.Context, action string, actor agent.Actor, params, out any) error
}

// How often each check runs, and how often a lasting problem is repeated.
const (
	sslEvery     = time.Hour
	updatesEvery = 24 * time.Hour
	remindEvery  = 24 * time.Hour
)

// Additional data for the encrypted secrets (binds each ciphertext to its use).
var (
	AADSMTPPassword = []byte("smtp_password")
	AADResendKey    = []byte("resend_api_key")
)

var actor = agent.Actor{Username: "system"}

// agentKey is the state of layte-agent itself (reported by the services check).
const agentKey = "agent"

// Checker runs the checks. Create it once in layte serve.
type Checker struct {
	Store    *store.Store
	Keyring  *auth.Keyring
	Agent    AgentCaller
	Log      *slog.Logger
	Hostname string
	Now      func() time.Time                       // nil: time.Now
	Sender   func(mail.Config) (mail.Sender, error) // nil: mail.New

	mu          sync.Mutex // one tick at a time
	lastSSL     time.Time
	lastUpdates time.Time
}

// Run checks every interval until ctx is cancelled. The first check runs
// one minute after start, so a restart doesn't race the services starting.
func (c *Checker) Run(ctx context.Context, interval time.Duration) {
	first := time.NewTimer(time.Minute)
	defer first.Stop()
	select {
	case <-ctx.Done():
		return
	case <-first.C:
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if err := c.Tick(ctx); err != nil && ctx.Err() == nil {
			c.Log.Error("alerts check", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// finding is one thing a check looked at.
type finding struct {
	key    string
	state  string // ok | warn | bad
	title  string // e.g. "nginx is failed"
	detail string // extra lines for the email
	need   int    // problem checks in a row before it counts (default 1)
}

// scope is the set of keys a check owns (by prefix); states under a scope
// that the check no longer reports (a deleted certificate) are forgotten.
type checkResult struct {
	prefix   string
	findings []finding
	partial  bool // the check couldn't see everything: keep states it didn't report
}

// Tick runs the checks that are due and sends at most one email.
func (c *Checker) Tick(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	cfg, err := c.Store.AlertSettings(ctx)
	if err != nil {
		return err
	}
	if !cfg.Enabled {
		return nil
	}
	sender, err := c.sender(cfg)
	if err != nil {
		return fmt.Errorf("email settings: %w", err)
	}
	now := c.now()

	var results []checkResult
	var off []string // prefixes of checks turned off: their states are dropped
	add := func(on bool, prefix string, run func() ([]finding, error)) {
		if !on {
			off = append(off, prefix)
			return
		}
		f, err := run()
		if err != nil {
			c.Log.Warn("alerts check failed", "check", prefix, "err", err)
			return
		}
		// The agent being down means the services weren't seen at all.
		partial := slices.ContainsFunc(f, func(x finding) bool { return x.key == agentKey && x.state != "ok" })
		results = append(results, checkResult{prefix, f, partial})
	}
	add(cfg.Services, "service:", func() ([]finding, error) { return c.checkServices(ctx) })
	if !cfg.Services {
		off = append(off, agentKey)
	}
	add(cfg.Disk, "disk:", func() ([]finding, error) { return c.checkDisk(ctx, cfg.DiskPercent) })
	if now.Sub(c.lastSSL) >= sslEvery || !cfg.SSL {
		add(cfg.SSL, "ssl:", func() ([]finding, error) { return c.checkSSL(ctx, now) })
		if cfg.SSL {
			c.lastSSL = now
		}
	}
	if now.Sub(c.lastUpdates) >= updatesEvery || !cfg.Updates {
		add(cfg.Updates, "updates", func() ([]finding, error) { return c.checkUpdates(ctx) })
		if cfg.Updates {
			c.lastUpdates = now
		}
	}

	report, err := c.evaluate(ctx, results, off, now)
	if err != nil {
		return err
	}
	if report.empty() {
		return nil
	}
	msg := mail.Message{From: cfg.From, To: cfg.To, Subject: report.subject(c.Hostname), Text: report.text(c.Hostname, now)}
	if err := sender.Send(ctx, msg); err != nil {
		return fmt.Errorf("send alert email: %w", err)
	}
	// Only mark as notified once the email is out, so a failed send is retried next tick.
	for _, k := range report.keys() {
		st := report.states[k]
		st.NotifiedAt = now
		if st.State == "ok" {
			if err := c.Store.DeleteAlertState(ctx, k); err != nil {
				return err
			}
			continue
		}
		if err := c.Store.SetAlertState(ctx, st); err != nil {
			return err
		}
	}
	c.Log.Info("alert email sent", "problems", len(report.problems), "reminders", len(report.reminders), "recovered", len(report.recovered))
	return nil
}

// report is what one email says.
type report struct {
	problems, reminders, recovered []finding
	states                         map[string]store.AlertState // to save once sent
}

func (r report) empty() bool { return len(r.problems)+len(r.reminders)+len(r.recovered) == 0 }

func (r report) keys() []string {
	var out []string
	for k := range r.states {
		out = append(out, k)
	}
	return out
}

func (r report) subject(host string) string {
	switch {
	case len(r.problems) == 1 && len(r.reminders) == 0:
		return fmt.Sprintf("[Layte] %s: %s", host, r.problems[0].title)
	case len(r.problems)+len(r.reminders) > 0:
		return fmt.Sprintf("[Layte] %s: %d problems", host, len(r.problems)+len(r.reminders))
	case len(r.recovered) == 1:
		return fmt.Sprintf("[Layte] %s: resolved: %s", host, r.recovered[0].title)
	default:
		return fmt.Sprintf("[Layte] %s: %d problems resolved", host, len(r.recovered))
	}
}

func (r report) text(host string, now time.Time) string {
	var b strings.Builder
	section := func(head string, fs []finding) {
		if len(fs) == 0 {
			return
		}
		b.WriteString(head + "\n")
		for _, f := range fs {
			b.WriteString("  - " + f.title + "\n")
			for _, line := range strings.Split(strings.TrimSpace(f.detail), "\n") {
				if line != "" {
					b.WriteString("      " + line + "\n")
				}
			}
		}
		b.WriteString("\n")
	}
	section("New problems:", r.problems)
	section("Still not fixed:", r.reminders)
	section("Resolved:", r.recovered)
	fmt.Fprintf(&b, "Server: %s\nChecked: %s\n\n", host, now.UTC().Format("2006-01-02 15:04 UTC"))
	b.WriteString("Sent by Layte Panel. Change these alerts in Settings → Email alerts.\n")
	return b.String()
}

// evaluate compares the findings with the stored states and decides what to
// email. States that need no email are saved right away.
func (c *Checker) evaluate(ctx context.Context, results []checkResult, off []string, now time.Time) (report, error) {
	prev, err := c.Store.AlertStates(ctx)
	if err != nil {
		return report{}, err
	}
	rep := report{states: map[string]store.AlertState{}}
	save := func(st store.AlertState) error { return c.Store.SetAlertState(ctx, st) }

	for key := range prev {
		for _, p := range off {
			if strings.HasPrefix(key, p) {
				if err := c.Store.DeleteAlertState(ctx, key); err != nil {
					return rep, err
				}
			}
		}
	}

	for _, res := range results {
		seen := map[string]bool{}
		for _, f := range res.findings {
			seen[f.key] = true
			old, had := prev[f.key]
			wasProblem := had && old.State != "ok" && old.Fails >= max(f.need, 1)

			if f.state == "ok" {
				if wasProblem && !old.NotifiedAt.IsZero() {
					rep.recovered = append(rep.recovered, f)
					rep.states[f.key] = store.AlertState{Key: f.key, State: "ok"}
				} else if had {
					if err := c.Store.DeleteAlertState(ctx, f.key); err != nil {
						return rep, err
					}
				}
				continue
			}

			st := store.AlertState{Key: f.key, State: f.state, Fails: 1, Detail: f.title, ChangedAt: now}
			if had && old.State != "ok" {
				st.Fails = old.Fails + 1
				st.NotifiedAt = old.NotifiedAt
				if old.State == f.state {
					st.ChangedAt = old.ChangedAt
				}
			}
			isProblem := st.Fails >= max(f.need, 1)
			switch {
			case !isProblem: // first failed check of a debounced item
				if err := save(st); err != nil {
					return rep, err
				}
			case st.NotifiedAt.IsZero() || (had && old.State != f.state): // new, or got worse (expiring → expired)
				rep.problems = append(rep.problems, f)
				rep.states[f.key] = st
			case now.Sub(st.NotifiedAt) >= remindEvery:
				rep.reminders = append(rep.reminders, f)
				rep.states[f.key] = st
			default:
				if err := save(st); err != nil {
					return rep, err
				}
			}
		}
		// Gone from the check (a certificate was deleted): forget it quietly.
		for key := range prev {
			if res.partial {
				break
			}
			if strings.HasPrefix(key, res.prefix) && !seen[key] {
				if err := c.Store.DeleteAlertState(ctx, key); err != nil {
					return rep, err
				}
			}
		}
	}
	return rep, nil
}

// checkServices: a service that should run (enabled) but isn't, or failed.
// The agent itself being unreachable is reported too. Both need two checks
// in a row, so a restart in progress doesn't send an email.
func (c *Checker) checkServices(ctx context.Context) ([]finding, error) {
	var svcs []actions.Service
	err := c.Agent.Call(ctx, "services.status", actor, nil, &svcs)
	var ae *agent.Error
	if err != nil && !errors.As(err, &ae) { // the socket couldn't be reached
		return []finding{{key: agentKey, state: "bad", need: 2,
			title:  "layte-agent is not responding",
			detail: "The panel can't reach its root helper. Run: sudo systemctl status layte-agent"}}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []finding{{key: agentKey, state: "ok", title: "layte-agent is responding again", need: 2}}
	for _, s := range svcs {
		if !s.Installed {
			continue
		}
		f := finding{key: "service:" + s.Name, state: "ok", need: 2, title: s.Name + " is running again"}
		if s.Active == "failed" || (s.Enabled == "enabled" && s.Active != "active") {
			f.state = "bad"
			f.title = fmt.Sprintf("%s is %s", s.Name, s.Active)
			f.detail = fmt.Sprintf("%s (%s/%s). Check it on the Services page, or: sudo systemctl status %s", s.Description, s.Active, s.Sub, s.Name)
		}
		out = append(out, f)
	}
	return out, nil
}

// checkDisk: a filesystem used at or over the threshold (like df: used of used+free).
func (c *Checker) checkDisk(ctx context.Context, percent int) ([]finding, error) {
	var info actions.SystemInfo
	if err := c.Agent.Call(ctx, "system.info", actor, nil, &info); err != nil {
		return nil, err
	}
	var out []finding
	for _, d := range info.Disks {
		if d.Used+d.Free == 0 {
			continue
		}
		used := float64(d.Used) * 100 / float64(d.Used+d.Free)
		f := finding{key: "disk:" + d.Path, state: "ok", title: fmt.Sprintf("disk %s is below %d%% again (%.0f%% used)", d.Path, percent, used)}
		if used >= float64(percent) {
			f.state = "bad"
			f.title = fmt.Sprintf("disk %s is %.0f%% full", d.Path, used)
			f.detail = fmt.Sprintf("%s free of %s. Find what uses the space on the Disk page.", gb(d.Free), gb(d.Total))
		}
		out = append(out, f)
	}
	return out, nil
}

// checkSSL: certificates under 21 days (renewal is failing) or expired.
func (c *Checker) checkSSL(ctx context.Context, now time.Time) ([]finding, error) {
	var certs []actions.Certificate
	if err := c.Agent.Call(ctx, "ssl.list", actor, nil, &certs); err != nil {
		return nil, err
	}
	siteList, err := c.Store.ListSites(ctx)
	if err != nil {
		return nil, err
	}
	var out []finding
	for _, cs := range sites.CertStatuses(certs, siteList, now) {
		name := cs.Domain
		if name == "" && len(cs.Domains) > 0 {
			name = cs.Domains[0]
		}
		if name == "" {
			name = cs.Name
		}
		f := finding{key: "ssl:" + cs.Name, state: "ok", title: "certificate for " + name + " was renewed"}
		switch cs.State {
		case sites.CertExpiring:
			f.state = "warn"
			f.title = fmt.Sprintf("certificate for %s expires in %d days", name, cs.DaysLeft)
		case sites.CertExpired:
			f.state = "bad"
			f.title = fmt.Sprintf("certificate for %s has expired", name)
		}
		if f.state != "ok" {
			f.detail = fmt.Sprintf("Domains: %s\nExpires: %s\ncertbot renews 30 days before expiry, so renewal is failing. Run: sudo certbot renew --dry-run",
				strings.Join(cs.Domains, ", "), cs.NotAfter.UTC().Format("2006-01-02"))
		}
		out = append(out, f)
	}
	return out, nil
}

// checkUpdates: security updates waiting (reminded daily while they wait).
func (c *Checker) checkUpdates(ctx context.Context) ([]finding, error) {
	var up actions.Updates
	if err := c.Agent.Call(ctx, "updates.pending", actor, nil, &up); err != nil {
		return nil, err
	}
	if up.Security == 0 {
		return []finding{{key: "updates", state: "ok", title: "security updates were installed"}}, nil
	}
	var names []string
	for _, p := range up.Packages {
		if p.Security && !p.Phased {
			names = append(names, p.Name+" "+p.Version)
		}
	}
	slices.Sort(names)
	if len(names) > 30 {
		names = append(names[:30], fmt.Sprintf("… and %d more", len(names)-30))
	}
	return []finding{{key: "updates", state: "warn",
		title:  fmt.Sprintf("%d security updates are waiting", up.Security),
		detail: strings.Join(names, "\n") + "\nInstall them on the Updates page."}}, nil
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Checker) sender(cfg store.AlertSettings) (mail.Sender, error) {
	mc, err := MailConfig(cfg, c.Keyring)
	if err != nil {
		return nil, err
	}
	if err := mail.CheckAddresses(cfg.From, cfg.To); err != nil {
		return nil, err
	}
	if c.Sender != nil {
		return c.Sender(mc)
	}
	return mail.New(mc)
}

// MailConfig turns the stored settings into a mail.Config, decrypting the secrets.
func MailConfig(cfg store.AlertSettings, kr *auth.Keyring) (mail.Config, error) {
	mc := mail.Config{Provider: cfg.Provider, Host: cfg.SMTPHost, Port: cfg.SMTPPort,
		Security: cfg.SMTPSecurity, Username: cfg.SMTPUsername}
	var err error
	if mc.Password, err = Open(kr, cfg.SMTPPasswordEnc, AADSMTPPassword); err != nil {
		return mc, fmt.Errorf("decrypt SMTP password: %w", err)
	}
	if mc.APIKey, err = Open(kr, cfg.ResendKeyEnc, AADResendKey); err != nil {
		return mc, fmt.Errorf("decrypt Resend API key: %w", err)
	}
	return mc, nil
}

// Seal encrypts a secret for the settings table ("" stays "").
func Seal(kr *auth.Keyring, secret string, aad []byte) (string, error) {
	if secret == "" {
		return "", nil
	}
	b, err := kr.Seal([]byte(secret), aad)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// Open decrypts what Seal stored ("" stays "").
func Open(kr *auth.Keyring, enc string, aad []byte) (string, error) {
	if enc == "" {
		return "", nil
	}
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	pt, err := kr.Open(b, aad)
	return string(pt), err
}

func gb(b uint64) string {
	return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
}

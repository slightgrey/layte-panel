package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/alerts"
	"github.com/slightgrey/layte-panel/internal/mail"
)

type recordSender struct {
	cfg  mail.Config
	sent []mail.Message
	err  error
}

func (r *recordSender) Send(_ context.Context, m mail.Message) error {
	r.sent = append(r.sent, m)
	return r.err
}

func alertForm(over map[string]any) map[string]any {
	f := map[string]any{
		"enabled": true, "provider": "smtp", "smtp_host": "smtp.example.com", "smtp_port": 587,
		"smtp_security": "starttls", "smtp_username": "apikey", "smtp_password": "s3cret-pw",
		"from": "alerts@example.com", "to": []string{"me@example.com"},
		"ssl": true, "services": true, "disk": true, "disk_percent": 90, "updates": true,
	}
	for k, v := range over {
		f[k] = v
	}
	return f
}

func TestAlertSettingsSaveAndRead(t *testing.T) {
	env := newTestEnv(t)
	c := env.loggedIn(t)

	st, body := c.do("GET", "/api/v1/settings/alerts", nil)
	if st != 200 || body["enabled"] != false || body["provider"] != "smtp" || body["disk_percent"] != float64(90) {
		t.Fatalf("defaults: %d %v", st, body)
	}

	st, body = c.do("PUT", "/api/v1/settings/alerts", alertForm(nil))
	if st != 200 || body["has_smtp_password"] != true || body["smtp_password"] != nil {
		t.Fatalf("save: %d %v", st, body)
	}

	// The password is stored encrypted and never returned.
	a, _ := env.st.AlertSettings(context.Background())
	if a.SMTPPasswordEnc == "" || strings.Contains(a.SMTPPasswordEnc, "s3cret-pw") {
		t.Fatalf("stored password %q", a.SMTPPasswordEnc)
	}
	if pw, _ := alerts.Open(env.kr, a.SMTPPasswordEnc, alerts.AADSMTPPassword); pw != "s3cret-pw" {
		t.Fatalf("decrypted %q", pw)
	}
	_, body = c.do("GET", "/api/v1/settings/alerts", nil)
	for k, v := range body {
		if s, ok := v.(string); ok && strings.Contains(s, "s3cret") {
			t.Fatalf("secret in %s", k)
		}
	}

	// Blank password keeps the stored one.
	st, body = c.do("PUT", "/api/v1/settings/alerts", alertForm(map[string]any{"smtp_password": "", "disk_percent": 80}))
	if st != 200 || body["has_smtp_password"] != true || body["disk_percent"] != float64(80) {
		t.Fatalf("keep password: %d %v", st, body)
	}
	b, _ := env.st.AlertSettings(context.Background())
	if b.SMTPPasswordEnc != a.SMTPPasswordEnc {
		t.Fatal("password changed by a blank field")
	}

	// The audit row says the password changed, without the password.
	var args string
	env.st.DB.QueryRow(`SELECT args_json FROM audit_log WHERE action='settings.alerts' ORDER BY id LIMIT 1`).Scan(&args)
	if !strings.Contains(args, `"smtp_password_changed":true`) || strings.Contains(args, "s3cret") {
		t.Fatalf("audit args %s", args)
	}
}

func TestAlertSettingsValidation(t *testing.T) {
	env := newTestEnv(t)
	c := env.loggedIn(t)
	tests := []struct {
		name string
		over map[string]any
	}{
		{"no recipients", map[string]any{"to": []string{}}},
		{"bad from", map[string]any{"from": "not-an-email"}},
		{"header injection", map[string]any{"to": []string{"me@example.com\r\nBcc: x@evil.test"}}},
		{"plain to remote", map[string]any{"smtp_security": "none"}},
		{"bad provider", map[string]any{"provider": "sendmail"}},
		{"disk level", map[string]any{"disk_percent": 10}},
		{"resend without key", map[string]any{"provider": "resend"}},
	}
	for _, tt := range tests {
		if st, body := c.do("PUT", "/api/v1/settings/alerts", alertForm(tt.over)); st != 400 {
			t.Errorf("%s: %d %v", tt.name, st, body)
		}
	}
	// Alerts off: an unfinished form may be saved.
	if st, body := c.do("PUT", "/api/v1/settings/alerts", alertForm(map[string]any{"enabled": false, "to": []string{}, "smtp_host": ""})); st != 200 {
		t.Errorf("draft with alerts off: %d %v", st, body)
	}
}

func TestAlertSettingsResend(t *testing.T) {
	env := newTestEnv(t)
	c := env.loggedIn(t)
	st, body := c.do("PUT", "/api/v1/settings/alerts", alertForm(map[string]any{"provider": "resend", "resend_api_key": "re_abc123"}))
	if st != 200 || body["has_resend_api_key"] != true {
		t.Fatalf("resend: %d %v", st, body)
	}
	a, _ := env.st.AlertSettings(context.Background())
	if key, _ := alerts.Open(env.kr, a.ResendKeyEnc, alerts.AADResendKey); key != "re_abc123" {
		t.Fatalf("resend key %q", key)
	}
}

func TestAlertTestEmail(t *testing.T) {
	env := newTestEnv(t)
	rec := &recordSender{}
	env.mailer = func(cfg mail.Config) (mail.Sender, error) { rec.cfg = cfg; return rec, nil }
	c := env.loggedIn(t)
	c.do("PUT", "/api/v1/settings/alerts", alertForm(nil))

	// Blank password: the saved one is used. Nothing new is saved.
	st, body := c.do("POST", "/api/v1/settings/alerts/test", alertForm(map[string]any{"smtp_password": "", "to": []string{"other@example.com"}}))
	if st != 200 || len(rec.sent) != 1 {
		t.Fatalf("test email: %d %v", st, body)
	}
	if rec.cfg.Password != "s3cret-pw" || rec.sent[0].To[0] != "other@example.com" || !strings.Contains(rec.sent[0].Subject, "test email") {
		t.Fatalf("sent with %+v: %+v", rec.cfg, rec.sent[0])
	}
	if a, _ := env.st.AlertSettings(context.Background()); a.To[0] != "me@example.com" {
		t.Fatal("test email saved the form")
	}

	rec.err = errors.New("535 5.7.8 Authentication failed")
	st, body = c.do("POST", "/api/v1/settings/alerts/test", alertForm(nil))
	e, _ := body["error"].(map[string]any)
	if st != 502 || e["code"] != "mail_failed" || !strings.Contains(e["message"].(string), "Authentication failed") {
		t.Fatalf("failed send: %d %v", st, body)
	}

	// Rate limited: 3 per minute per admin.
	c.do("POST", "/api/v1/settings/alerts/test", alertForm(nil))
	if st, _ := c.do("POST", "/api/v1/settings/alerts/test", alertForm(nil)); st != 429 {
		t.Fatalf("not rate limited: %d", st)
	}
}

func TestAlertSettingsAdminOnly(t *testing.T) {
	env := newTestEnv(t)
	if st, _ := env.client(t).do("GET", "/api/v1/settings/alerts", nil); st != 401 {
		t.Fatalf("anonymous: %d", st)
	}
}

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/alerts"
	"github.com/slightgrey/layte-panel/internal/mail"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// alertSettingsJSON is the Email alerts form. Secrets are write-only: the
// response says only whether one is set; an empty one in a request keeps
// the stored value.
type alertSettingsJSON struct {
	Enabled      bool     `json:"enabled"`
	Provider     string   `json:"provider"` // smtp | resend
	SMTPHost     string   `json:"smtp_host"`
	SMTPPort     int      `json:"smtp_port"`
	SMTPSecurity string   `json:"smtp_security"` // starttls | tls | none
	SMTPUsername string   `json:"smtp_username"`
	From         string   `json:"from"`
	To           []string `json:"to"`
	SSL          bool     `json:"ssl"`
	Services     bool     `json:"services"`
	Disk         bool     `json:"disk"`
	DiskPercent  int      `json:"disk_percent"`
	Updates      bool     `json:"updates"`

	// Requests only.
	SMTPPassword string `json:"smtp_password,omitempty"`
	ResendAPIKey string `json:"resend_api_key,omitempty"`
	// Responses only.
	HasSMTPPassword bool `json:"has_smtp_password"`
	HasResendAPIKey bool `json:"has_resend_api_key"`
}

func alertSettingsOut(a store.AlertSettings) alertSettingsJSON {
	to := a.To
	if to == nil {
		to = []string{}
	}
	return alertSettingsJSON{
		Enabled: a.Enabled, Provider: a.Provider, SMTPHost: a.SMTPHost, SMTPPort: a.SMTPPort,
		SMTPSecurity: a.SMTPSecurity, SMTPUsername: a.SMTPUsername, From: a.From, To: to,
		SSL: a.SSL, Services: a.Services, Disk: a.Disk, DiskPercent: a.DiskPercent, Updates: a.Updates,
		HasSMTPPassword: a.SMTPPasswordEnc != "", HasResendAPIKey: a.ResendKeyEnc != "",
	}
}

// GET /api/v1/settings/alerts
func (s *server) handleAlertSettings(w http.ResponseWriter, r *http.Request) {
	a, err := s.Store.AlertSettings(r.Context())
	if err != nil {
		s.internalError(w, "alert settings", err)
		return
	}
	writeJSON(w, http.StatusOK, alertSettingsOut(a))
}

// merge applies the form to the stored settings (keeping secrets that were
// left blank) and checks it. complete: the email settings must be usable
// (alerts on, or a test email).
func (s *server) mergeAlertSettings(r *http.Request, req alertSettingsJSON, complete bool) (store.AlertSettings, mail.Config, error) {
	a, err := s.Store.AlertSettings(r.Context())
	if err != nil {
		return a, mail.Config{}, err
	}
	var to []string
	for _, addr := range req.To {
		if addr = strings.TrimSpace(addr); addr != "" && !slices.Contains(to, addr) {
			to = append(to, addr)
		}
	}
	a.Enabled = req.Enabled
	a.Provider = req.Provider
	a.SMTPHost = strings.TrimSpace(req.SMTPHost)
	a.SMTPPort = req.SMTPPort
	a.SMTPSecurity = req.SMTPSecurity
	a.SMTPUsername = strings.TrimSpace(req.SMTPUsername)
	a.From = strings.TrimSpace(req.From)
	a.To = to
	a.SSL, a.Services, a.Disk, a.Updates = req.SSL, req.Services, req.Disk, req.Updates
	a.DiskPercent = req.DiskPercent

	if a.Provider != mail.ProviderSMTP && a.Provider != mail.ProviderResend {
		return a, mail.Config{}, badInput("choose SMTP or Resend")
	}
	if !slices.Contains([]string{mail.SecuritySTARTTLS, mail.SecurityTLS, mail.SecurityNone}, a.SMTPSecurity) {
		return a, mail.Config{}, badInput("unknown SMTP security " + strconv.Quote(a.SMTPSecurity))
	}
	if a.DiskPercent < 50 || a.DiskPercent > 99 {
		return a, mail.Config{}, badInput("the disk alert level must be between 50% and 99%")
	}
	if len(a.SMTPHost) > 253 || len(a.SMTPUsername) > 256 || len(a.From) > 254 {
		return a, mail.Config{}, badInput("a value is too long")
	}
	if a.SMTPPort == 0 {
		a.SMTPPort = 587
	}

	// Secrets: a new one replaces the stored one; no SMTP username means no password.
	if req.SMTPPassword != "" {
		if a.SMTPPasswordEnc, err = alerts.Seal(s.Keyring, req.SMTPPassword, alerts.AADSMTPPassword); err != nil {
			return a, mail.Config{}, err
		}
	}
	if a.SMTPUsername == "" {
		a.SMTPPasswordEnc = ""
	}
	if key := strings.TrimSpace(req.ResendAPIKey); key != "" {
		if a.ResendKeyEnc, err = alerts.Seal(s.Keyring, key, alerts.AADResendKey); err != nil {
			return a, mail.Config{}, err
		}
	}

	mc, err := alerts.MailConfig(a, s.Keyring)
	if err != nil {
		return a, mc, err
	}
	// Saved with alerts off, the form may be unfinished, but what's there must be valid.
	if complete {
		if err := mail.CheckAddresses(a.From, a.To); err != nil {
			return a, mc, badInput(err.Error())
		}
	} else {
		if len(a.To) > mail.MaxRecipients {
			return a, mc, badInput(fmt.Sprintf("at most %d alert addresses", mail.MaxRecipients))
		}
		for _, addr := range append([]string{a.From}, a.To...) {
			if err := validate.Email(addr); addr != "" && err != nil {
				return a, mc, badInput(err.Error())
			}
		}
	}
	if complete {
		if err := mc.Validate(); err != nil {
			return a, mc, badInput(err.Error())
		}
	}
	return a, mc, nil
}

// inputError is a message for the user (400), not an internal failure.
type inputError struct{ msg string }

func (e inputError) Error() string { return e.msg }
func badInput(msg string) error    { return inputError{msg} }

func (s *server) writeSettingsError(w http.ResponseWriter, err error) {
	var ie inputError
	if errors.As(err, &ie) {
		writeError(w, http.StatusBadRequest, "invalid_settings", ie.msg)
		return
	}
	s.internalError(w, "alert settings", err)
}

// PUT /api/v1/settings/alerts
func (s *server) handleSaveAlertSettings(w http.ResponseWriter, r *http.Request) {
	var req alertSettingsJSON
	if !decodeJSON(w, r, &req) {
		return
	}
	a, _, err := s.mergeAlertSettings(r, req, req.Enabled)
	if err != nil {
		s.writeSettingsError(w, err)
		return
	}
	if err := s.Store.SetAlertSettings(r.Context(), a); err != nil {
		s.internalError(w, "save alert settings", err)
		return
	}
	s.auditPanel(r, "settings.alerts", map[string]any{
		"enabled": a.Enabled, "provider": a.Provider, "smtp_host": a.SMTPHost, "smtp_port": a.SMTPPort,
		"smtp_security": a.SMTPSecurity, "smtp_username": a.SMTPUsername, "from": a.From, "to": a.To,
		"ssl": a.SSL, "services": a.Services, "disk": a.Disk, "disk_percent": a.DiskPercent, "updates": a.Updates,
		"smtp_password_changed": req.SMTPPassword != "", "resend_api_key_changed": req.ResendAPIKey != "",
	})
	writeJSON(w, http.StatusOK, alertSettingsOut(a))
}

// POST /api/v1/settings/alerts/test — send a test email with the form's
// settings (blank secrets: the saved ones). Nothing is saved.
func (s *server) handleTestAlertEmail(w http.ResponseWriter, r *http.Request) {
	si, _ := sessionFrom(r.Context())
	if !s.mailLimiter.Allow(strconv.FormatInt(si.User.ID, 10)) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many test emails; wait a minute")
		return
	}
	var req alertSettingsJSON
	if !decodeJSON(w, r, &req) {
		return
	}
	a, mc, err := s.mergeAlertSettings(r, req, true)
	if err != nil {
		s.writeSettingsError(w, err)
		return
	}
	newSender := mail.New
	if s.MailSender != nil { // tests
		newSender = s.MailSender
	}
	sender, err := newSender(mc)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_settings", err.Error())
		return
	}
	host := r.Host
	if s.Hostname != "" {
		host = s.Hostname
	}
	msg := mail.Message{
		From:    a.From,
		To:      a.To,
		Subject: "[Layte] " + host + ": test email",
		Text: fmt.Sprintf("This is a test email from Layte Panel on %s.\n\nIf you can read this, email alerts work. Sent %s.\n",
			host, s.Now().UTC().Format("2006-01-02 15:04 UTC")),
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	if err := sender.Send(ctx, msg); err != nil {
		s.Log.Warn("test email failed", "provider", mc.Provider, "err", err)
		m := err.Error()
		if len(m) > 300 {
			m = m[:300] + "…"
		}
		writeError(w, http.StatusBadGateway, "mail_failed", m)
		return
	}
	s.auditPanel(r, "settings.alerts.test", map[string]any{"provider": mc.Provider, "to": a.To})
	writeJSON(w, http.StatusOK, map[string]any{"sent": true, "to": a.To})
}

package store

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Alert setting keys (rows in settings).
const (
	settingAlertsEnabled = "alerts_enabled"
	settingMailProvider  = "mail_provider"
	settingSMTPHost      = "smtp_host"
	settingSMTPPort      = "smtp_port"
	settingSMTPSecurity  = "smtp_security"
	settingSMTPUsername  = "smtp_username"
	settingSMTPPassword  = "smtp_password_enc"
	settingResendKey     = "resend_api_key_enc"
	settingMailFrom      = "mail_from"
	settingAlertTo       = "alert_to"
	settingAlertSSL      = "alert_ssl"
	settingAlertServices = "alert_services"
	settingAlertDisk     = "alert_disk"
	settingAlertDiskPct  = "alert_disk_percent"
	settingAlertUpdates  = "alert_updates"
	defaultDiskPercent   = 90
	defaultSMTPPort      = 587
	defaultSMTPSecurity  = "starttls"
	defaultMailProvider  = "smtp"
)

var alertKeys = []string{
	settingAlertsEnabled, settingMailProvider, settingSMTPHost, settingSMTPPort, settingSMTPSecurity,
	settingSMTPUsername, settingSMTPPassword, settingResendKey, settingMailFrom, settingAlertTo,
	settingAlertSSL, settingAlertServices, settingAlertDisk, settingAlertDiskPct, settingAlertUpdates,
}

// AlertSettings is the Email alerts configuration. The two secrets are kept
// encrypted (base64 of auth.Keyring.Seal); "" means not set.
type AlertSettings struct {
	Enabled         bool
	Provider        string // smtp | resend
	SMTPHost        string
	SMTPPort        int
	SMTPSecurity    string // starttls | tls | none
	SMTPUsername    string
	SMTPPasswordEnc string
	ResendKeyEnc    string
	From            string
	To              []string
	SSL             bool
	Services        bool
	Disk            bool
	DiskPercent     int
	Updates         bool
}

// AlertSettings loads the alert settings, with defaults for anything unset.
func (s *Store) AlertSettings(ctx context.Context) (AlertSettings, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT key, value FROM settings WHERE key IN (`+placeholders(len(alertKeys))+`)`, anySlice(alertKeys)...)
	if err != nil {
		return AlertSettings{}, fmt.Errorf("load alert settings: %w", err)
	}
	defer rows.Close()
	v := map[string]string{}
	for rows.Next() {
		var k, val string
		if err := rows.Scan(&k, &val); err != nil {
			return AlertSettings{}, err
		}
		v[k] = val
	}
	if err := rows.Err(); err != nil {
		return AlertSettings{}, err
	}

	flag := func(k string, def bool) bool {
		if s, ok := v[k]; ok {
			return s == "1"
		}
		return def
	}
	num := func(k string, def int) int {
		if n, err := strconv.Atoi(v[k]); err == nil {
			return n
		}
		return def
	}
	str := func(k, def string) string {
		if s := v[k]; s != "" {
			return s
		}
		return def
	}
	a := AlertSettings{
		Enabled:         flag(settingAlertsEnabled, false),
		Provider:        str(settingMailProvider, defaultMailProvider),
		SMTPHost:        v[settingSMTPHost],
		SMTPPort:        num(settingSMTPPort, defaultSMTPPort),
		SMTPSecurity:    str(settingSMTPSecurity, defaultSMTPSecurity),
		SMTPUsername:    v[settingSMTPUsername],
		SMTPPasswordEnc: v[settingSMTPPassword],
		ResendKeyEnc:    v[settingResendKey],
		From:            v[settingMailFrom],
		SSL:             flag(settingAlertSSL, true),
		Services:        flag(settingAlertServices, true),
		Disk:            flag(settingAlertDisk, true),
		DiskPercent:     num(settingAlertDiskPct, defaultDiskPercent),
		Updates:         flag(settingAlertUpdates, true),
	}
	if to := v[settingAlertTo]; to != "" {
		a.To = strings.Split(to, ",")
	}
	return a, nil
}

// SetAlertSettings stores every alert setting in one transaction.
func (s *Store) SetAlertSettings(ctx context.Context, a AlertSettings) error {
	b := func(x bool) string {
		if x {
			return "1"
		}
		return "0"
	}
	vals := map[string]string{
		settingAlertsEnabled: b(a.Enabled),
		settingMailProvider:  a.Provider,
		settingSMTPHost:      a.SMTPHost,
		settingSMTPPort:      strconv.Itoa(a.SMTPPort),
		settingSMTPSecurity:  a.SMTPSecurity,
		settingSMTPUsername:  a.SMTPUsername,
		settingSMTPPassword:  a.SMTPPasswordEnc,
		settingResendKey:     a.ResendKeyEnc,
		settingMailFrom:      a.From,
		settingAlertTo:       strings.Join(a.To, ","),
		settingAlertSSL:      b(a.SSL),
		settingAlertServices: b(a.Services),
		settingAlertDisk:     b(a.Disk),
		settingAlertDiskPct:  strconv.Itoa(a.DiskPercent),
		settingAlertUpdates:  b(a.Updates),
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // no-op after Commit
	for k, v := range vals {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return fmt.Errorf("save alert setting %s: %w", k, err)
		}
	}
	return tx.Commit()
}

// AlertState is what a check last saw for one thing (a service, a disk, a cert).
type AlertState struct {
	Key        string
	State      string // ok | warn | bad
	Fails      int
	Detail     string
	ChangedAt  time.Time
	NotifiedAt time.Time // zero: never emailed
}

// AlertStates returns every stored state by key.
func (s *Store) AlertStates(ctx context.Context) (map[string]AlertState, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT key, state, fails, detail, changed_at, notified_at FROM alert_state`)
	if err != nil {
		return nil, fmt.Errorf("load alert state: %w", err)
	}
	defer rows.Close()
	out := map[string]AlertState{}
	for rows.Next() {
		var a AlertState
		var changed, notified int64
		if err := rows.Scan(&a.Key, &a.State, &a.Fails, &a.Detail, &changed, &notified); err != nil {
			return nil, err
		}
		a.ChangedAt = time.Unix(changed, 0)
		if notified > 0 {
			a.NotifiedAt = time.Unix(notified, 0)
		}
		out[a.Key] = a
	}
	return out, rows.Err()
}

// SetAlertState stores (or replaces) one state.
func (s *Store) SetAlertState(ctx context.Context, a AlertState) error {
	var notified int64
	if !a.NotifiedAt.IsZero() {
		notified = a.NotifiedAt.Unix()
	}
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO alert_state (key, state, fails, detail, changed_at, notified_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET state=excluded.state, fails=excluded.fails, detail=excluded.detail,
		   changed_at=excluded.changed_at, notified_at=excluded.notified_at`,
		a.Key, a.State, a.Fails, a.Detail, a.ChangedAt.Unix(), notified)
	if err != nil {
		return fmt.Errorf("save alert state %s: %w", a.Key, err)
	}
	return nil
}

// DeleteAlertState forgets one state.
func (s *Store) DeleteAlertState(ctx context.Context, key string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM alert_state WHERE key=?`, key)
	return err
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func anySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

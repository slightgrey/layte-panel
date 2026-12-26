package store

import (
	"context"
	"database/sql"
	"errors"
)

// Setting keys.
const (
	SettingLetsEncryptEmail = "letsencrypt_email"
	// SettingVhostVersion is the nginx template version all sites were last
	// rewritten with (sites.RefreshVhosts).
	SettingVhostVersion = "vhost_version"
)

// Setting returns a setting's value, or "" if unset.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetSetting stores a setting.
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

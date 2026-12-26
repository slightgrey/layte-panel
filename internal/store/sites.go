package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/slightgrey/layte-panel/internal/pagecache"
	"github.com/slightgrey/layte-panel/internal/phpini"
	"github.com/slightgrey/layte-panel/internal/redirects"
	"github.com/slightgrey/layte-panel/internal/templates"
)

type Site struct {
	ID         int64    `json:"id"`
	Domain     string   `json:"domain"`
	Aliases    []string `json:"aliases"`
	SystemUser string   `json:"system_user"`
	RootPath   string   `json:"root_path"`
	PHPVersion string   `json:"php_version"`
	Managed    bool     `json:"managed"`
	Source     string   `json:"source"`  // created | imported
	Adopted    bool     `json:"adopted"` // imported, then adopted: runs as SystemUser with a Layte pool
	// NginxManaged: an adopted site whose vhost and pool Layte took over
	// (rendered from its templates, keeping the site's own web root).
	NginxManaged bool `json:"nginx_managed"`
	WordPress    bool `json:"wordpress"`
	// Kind is what runs the site: php (WordPress too), laravel, static or node.
	Kind string `json:"kind"`
	// App is how a static or Node.js site runs (empty for PHP sites).
	App       App    `json:"app"`
	SSL       bool   `json:"ssl"`
	DBName    string `json:"db_name"`
	DBUser    string `json:"db_user"`
	Status    string `json:"status"`
	NginxConf string `json:"nginx_conf"`
	FPMPool   string `json:"fpm_pool"`
	CertPath  string `json:"cert_path"`
	// PHPSettings are the site's PHP settings (managed sites; zero = defaults).
	PHPSettings phpini.Settings `json:"php_settings"`
	// PageCache is the site's page cache (managed WordPress sites).
	PageCache pagecache.Settings `json:"page_cache"`
	// Redirects are the site's redirects (sites whose vhost Layte renders).
	Redirects []redirects.Redirect `json:"redirects"`
	// SFTP is the site's SFTP login (created and adopted sites).
	SFTP SFTP `json:"sftp"`
	// ObjectCache is the site's Redis object cache (WordPress sites).
	ObjectCache ObjectCache `json:"object_cache"`
	// ParentSiteID is set on a subdomain site: it belongs to that main site
	// (and its site account) and shares its Linux user. 0 = a main site.
	ParentSiteID int64 `json:"parent_site_id,omitempty"`
	// BlockPHPShell disables PHP's shell functions in the site's pool (set
	// for a site login's sites; an admin can allow them per site).
	BlockPHPShell bool `json:"block_php_shell"`
	// OwnFPM: the site's PHP runs in its site login's own PHP-FPM master,
	// inside the login's resource limits.
	OwnFPM    bool      `json:"own_fpm"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const siteCols = `id, domain, aliases_json, system_user, root_path, php_version, managed, source, wordpress, ssl,
	db_name, db_user, status, nginx_conf, fpm_pool, cert_path, adopted, php_settings_json, page_cache_json, nginx_managed, redirects_json, sftp_json, object_cache_json, parent_site_id, block_php_shell, own_fpm, kind, app_json, app_port, created_at, updated_at`

func scanSite(row interface{ Scan(...any) error }) (Site, error) {
	var s Site
	var aliases, php, cache, redirs, sftp, ocache, app string
	var created, updated int64
	var parent, port sql.NullInt64
	err := row.Scan(&s.ID, &s.Domain, &aliases, &s.SystemUser, &s.RootPath, &s.PHPVersion, &s.Managed, &s.Source,
		&s.WordPress, &s.SSL, &s.DBName, &s.DBUser, &s.Status, &s.NginxConf, &s.FPMPool, &s.CertPath, &s.Adopted, &php, &cache, &s.NginxManaged, &redirs, &sftp, &ocache, &parent, &s.BlockPHPShell, &s.OwnFPM, &s.Kind, &app, &port, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Site{}, ErrNotFound
	}
	if err != nil {
		return Site{}, err
	}
	if err := json.Unmarshal([]byte(aliases), &s.Aliases); err != nil || s.Aliases == nil {
		s.Aliases = []string{}
	}
	json.Unmarshal([]byte(php), &s.PHPSettings) // bad JSON: defaults
	json.Unmarshal([]byte(cache), &s.PageCache)
	if json.Unmarshal([]byte(redirs), &s.Redirects) != nil || s.Redirects == nil {
		s.Redirects = []redirects.Redirect{}
	}
	json.Unmarshal([]byte(sftp), &s.SFTP)
	json.Unmarshal([]byte(ocache), &s.ObjectCache)
	json.Unmarshal([]byte(app), &s.App)
	s.App.Port = int(port.Int64)
	if s.SFTP.Keys == nil {
		s.SFTP.Keys = []SFTPKey{}
	}
	s.ParentSiteID = parent.Int64
	s.CreatedAt, s.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return s, nil
}

// LayteConfigs reports whether Layte renders the site's nginx vhost and PHP
// pool from its templates: sites it created, and adopted sites it took over.
// PHP switching, PHP settings, the page cache and Layte certificates need it.
func (s Site) LayteConfigs() bool { return s.Managed || (s.Adopted && s.NginxManaged) }

// UsesPHP reports whether PHP runs the site (static and Node.js sites have none).
func (s Site) UsesPHP() bool { return templates.UsesPHP(s.Kind) }

// App is how a static or Node.js site runs.
type App struct {
	// SPA (static sites): unknown addresses open index.html.
	SPA bool `json:"spa,omitempty"`
	// Node is the Node.js line the app runs on, like "24".
	Node string `json:"node,omitempty"`
	// Start is what starts the app: a package.json script ("start") or a
	// file ("server.js").
	Start string `json:"start,omitempty"`
	// MemoryMB is the app's own RAM limit.
	MemoryMB int `json:"memory_mb,omitempty"`
	// Port the app listens on (127.0.0.1), kept in its own unique column.
	Port int `json:"port,omitempty"`
	// Preset is what the site was made for ("shopify-app", "hydrogen"): the
	// panel shows its guide. It changes nothing else.
	Preset string `json:"preset,omitempty"`
	Source
	// Current is the version that is live, Previous the one before it, which
	// Roll back returns to (if CanRollBack).
	Current     Deployed `json:"current"`
	Previous    Deployed `json:"previous"`
	CanRollBack bool     `json:"can_roll_back,omitempty"`
}

// Source is the Git repository a static, Node.js or Laravel site is deployed from.
type Source struct {
	Repo   string `json:"repo,omitempty"`   // https://… or git@host:path
	Branch string `json:"branch,omitempty"` // "" = the repository's default
	Subdir string `json:"subdir,omitempty"` // the project's folder in it
	Output string `json:"output,omitempty"` // static: the build's folder ("" = Layte finds it)
	Setup  string `json:"setup,omitempty"`  // Node.js: package.json script run before a new version starts
}

// Deployed is one version of the site. The zero value means uploaded files.
type Deployed struct {
	// Dir (Node.js) is the app's folder: releases/<id>, plus the subfolder.
	Dir    string `json:"dir,omitempty"`
	Commit string `json:"commit,omitempty"`
	At     int64  `json:"at,omitempty"`
}

func phpSettingsJSON(p phpini.Settings) string { return toJSON(p) }

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// SFTP is a site's SFTP login state. Passwords are never stored: Password
// only says whether password logins are allowed.
type SFTP struct {
	Enabled  bool      `json:"enabled"`
	Password bool      `json:"password"`
	Keys     []SFTPKey `json:"keys"`
}

// ObjectCache is a site's Redis object cache state.
type ObjectCache struct {
	Enabled bool `json:"enabled"`
	// InstalledPlugin: Layte installed the Redis Object Cache plugin, so it
	// deletes it again when the cache is turned off.
	InstalledPlugin bool `json:"installed_plugin,omitempty"`
}

// SFTPKey is one authorized public key.
type SFTPKey struct {
	Key         string `json:"key"`         // "type base64 [comment]"
	Fingerprint string `json:"fingerprint"` // SHA256:…
}

func redirectsJSON(r []redirects.Redirect) string {
	if r == nil {
		r = []redirects.Redirect{}
	}
	return toJSON(r)
}

func aliasesJSON(a []string) string {
	if a == nil {
		a = []string{}
	}
	b, _ := json.Marshal(a)
	return string(b)
}

// CreateSite inserts a site and returns its id.
func (s *Store) CreateSite(ctx context.Context, x Site) (int64, error) {
	now := time.Now().Unix()
	res, err := s.DB.ExecContext(ctx, `INSERT INTO sites
		(domain, aliases_json, system_user, root_path, php_version, managed, source, wordpress, ssl, db_name, db_user, status, nginx_conf, fpm_pool, cert_path, php_settings_json, page_cache_json, parent_site_id, block_php_shell, own_fpm, kind, app_json, app_port, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		x.Domain, aliasesJSON(x.Aliases), x.SystemUser, x.RootPath, x.PHPVersion, x.Managed, x.Source, x.WordPress, x.SSL,
		x.DBName, x.DBUser, x.Status, x.NginxConf, x.FPMPool, x.CertPath, phpSettingsJSON(x.PHPSettings), toJSON(x.PageCache), nullID(x.ParentSiteID), x.BlockPHPShell, x.OwnFPM, cmp.Or(x.Kind, "php"), toJSON(x.App), nullID(int64(x.App.Port)), now, now)
	if err != nil {
		if isUniqueViolation(err) {
			return 0, fmt.Errorf("site %s: %w", x.Domain, ErrExists)
		}
		return 0, fmt.Errorf("create site %s: %w", x.Domain, err)
	}
	return res.LastInsertId()
}

// UpdateSite saves every mutable column of x (matched by id).
func (s *Store) UpdateSite(ctx context.Context, x Site) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET aliases_json=?, system_user=?, root_path=?, php_version=?, managed=?,
		wordpress=?, ssl=?, db_name=?, db_user=?, status=?, nginx_conf=?, fpm_pool=?, cert_path=?, adopted=?, php_settings_json=?, page_cache_json=?, nginx_managed=?, redirects_json=?, sftp_json=?, object_cache_json=?, block_php_shell=?, own_fpm=?, updated_at=? WHERE id=?`,
		aliasesJSON(x.Aliases), x.SystemUser, x.RootPath, x.PHPVersion, x.Managed, x.WordPress, x.SSL,
		x.DBName, x.DBUser, x.Status, x.NginxConf, x.FPMPool, x.CertPath, x.Adopted, phpSettingsJSON(x.PHPSettings), toJSON(x.PageCache), x.NginxManaged, redirectsJSON(x.Redirects), toJSON(x.SFTP), toJSON(x.ObjectCache), x.BlockPHPShell, x.OwnFPM, time.Now().Unix(), x.ID)
	if err != nil {
		return fmt.Errorf("update site %s: %w", x.Domain, err)
	}
	return nil
}

func (s *Store) SetSiteStatus(ctx context.Context, id int64, status string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET status=?, updated_at=? WHERE id=?`, status, time.Now().Unix(), id)
	return err
}

func (s *Store) DeleteSite(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM sites WHERE id=?`, id)
	return err
}

func (s *Store) SiteByID(ctx context.Context, id int64) (Site, error) {
	return scanSite(s.DB.QueryRowContext(ctx, `SELECT `+siteCols+` FROM sites WHERE id=?`, id))
}

func (s *Store) SiteByDomain(ctx context.Context, domain string) (Site, error) {
	return scanSite(s.DB.QueryRowContext(ctx, `SELECT `+siteCols+` FROM sites WHERE domain=?`, domain))
}

// ListSites returns all sites ordered by domain.
func (s *Store) ListSites(ctx context.Context) ([]Site, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+siteCols+` FROM sites ORDER BY domain`)
	if err != nil {
		return nil, fmt.Errorf("list sites: %w", err)
	}
	defer rows.Close()
	out := []Site{}
	for rows.Next() {
		x, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// SitesForAccount returns a site account's sites: the main site and its
// subdomains, ordered by domain.
func (s *Store) SitesForAccount(ctx context.Context, mainID int64) ([]Site, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+siteCols+` FROM sites WHERE id=? OR parent_site_id=? ORDER BY domain`, mainID, mainID)
	if err != nil {
		return nil, fmt.Errorf("list account sites: %w", err)
	}
	defer rows.Close()
	out := []Site{}
	for rows.Next() {
		x, err := scanSite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// CountSubdomains counts the subdomain sites of a main site.
func (s *Store) CountSubdomains(ctx context.Context, mainID int64) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE parent_site_id=?`, mainID).Scan(&n)
	return n, err
}

// SetBlockPHPShell changes only the site's PHP shell flag (other columns
// may be changing in a running job).
func (s *Store) SetBlockPHPShell(ctx context.Context, id int64, block bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET block_php_shell=?, updated_at=? WHERE id=?`, block, time.Now().Unix(), id)
	return err
}

// SetOwnFPM records where the site's PHP pool runs (and its pool path).
func (s *Store) SetOwnFPM(ctx context.Context, id int64, own bool, poolPath string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET own_fpm=?, fpm_pool=?, updated_at=? WHERE id=?`, own, poolPath, time.Now().Unix(), id)
	return err
}

// UpdateSiteApp changes parts of how the site's app runs, on top of what is
// stored now.
func (s *Store) UpdateSiteApp(ctx context.Context, id int64, change func(*App)) error {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	site, err := s.SiteByID(ctx, id)
	if err != nil {
		return err
	}
	change(&site.App)
	return s.SetSiteApp(ctx, id, site.App)
}

// SetSiteApp saves how the site's app runs. Its port never changes.
func (s *Store) SetSiteApp(ctx context.Context, id int64, app App) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sites SET app_json=?, updated_at=? WHERE id=?`, toJSON(app), time.Now().Unix(), id)
	return err
}

// FreeAppPort is the first port in the range that no site has and that
// isn't in used (ports other programs on the server listen on).
func (s *Store) FreeAppPort(ctx context.Context, used []int) (int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT app_port FROM sites WHERE app_port IS NOT NULL`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	taken := slices.Clone(used)
	for rows.Next() {
		var p int
		if err := rows.Scan(&p); err != nil {
			return 0, err
		}
		taken = append(taken, p)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for p := templates.MinAppPort; p <= templates.MaxAppPort; p++ {
		if !slices.Contains(taken, p) {
			return p, nil
		}
	}
	return 0, errors.New("no free port for another Node.js app")
}

// SitesUsingUser counts the sites that run as the Linux user.
func (s *Store) SitesUsingUser(ctx context.Context, user string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE system_user=?`, user).Scan(&n)
	return n, err
}

// SystemUserInUse reports whether any site uses the Linux user name.
func (s *Store) SystemUserInUse(ctx context.Context, user string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE system_user=?`, user).Scan(&n)
	return n > 0, err
}

// ReplaceImported syncs imported (unmanaged) sites with a fresh scan: rows
// are upserted by domain and imported rows no longer found are removed.
// Managed sites are never touched; a scanned domain that matches a managed
// site is skipped.
func (s *Store) ReplaceImported(ctx context.Context, found []Site) (added, removed int, err error) {
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		seen := map[string]bool{}
		now := time.Now().Unix()
		for _, x := range found {
			seen[x.Domain] = true
			var managed, adopted bool
			err := tx.QueryRowContext(ctx, `SELECT managed, adopted FROM sites WHERE domain=?`, x.Domain).Scan(&managed, &adopted)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				_, err = tx.ExecContext(ctx, `INSERT INTO sites
					(domain, aliases_json, system_user, root_path, php_version, managed, source, wordpress, ssl, status, nginx_conf, cert_path, created_at, updated_at)
					VALUES (?, ?, ?, ?, ?, 0, 'imported', ?, ?, 'active', ?, ?, ?, ?)`,
					x.Domain, aliasesJSON(x.Aliases), x.SystemUser, x.RootPath, x.PHPVersion, x.WordPress, x.SSL, x.NginxConf, x.CertPath, now, now)
				if err != nil {
					return err
				}
				added++
			case err != nil:
				return err
			case adopted:
				// The vhost is still the admin's, so follow it; the user, pool and
				// PHP version are Layte's now.
				_, err = tx.ExecContext(ctx, `UPDATE sites SET aliases_json=?, root_path=?, wordpress=?, ssl=?, nginx_conf=?, cert_path=?, updated_at=?
					WHERE domain=? AND adopted=1`,
					aliasesJSON(x.Aliases), x.RootPath, x.WordPress, x.SSL, x.NginxConf, x.CertPath, now, x.Domain)
				if err != nil {
					return err
				}
			case !managed:
				_, err = tx.ExecContext(ctx, `UPDATE sites SET aliases_json=?, system_user=?, root_path=?, php_version=?, wordpress=?, ssl=?, nginx_conf=?, cert_path=?, updated_at=?
					WHERE domain=? AND managed=0`,
					aliasesJSON(x.Aliases), x.SystemUser, x.RootPath, x.PHPVersion, x.WordPress, x.SSL, x.NginxConf, x.CertPath, now, x.Domain)
				if err != nil {
					return err
				}
			}
		}
		// Adopted sites are never dropped by a scan: they own a Linux user and a
		// pool, so removing them is a deliberate action.
		rows, err := tx.QueryContext(ctx, `SELECT id, domain FROM sites WHERE managed=0 AND adopted=0`)
		if err != nil {
			return err
		}
		var gone []int64
		for rows.Next() {
			var id int64
			var d string
			if err := rows.Scan(&id, &d); err != nil {
				rows.Close()
				return err
			}
			if !seen[d] {
				gone = append(gone, id)
			}
		}
		rows.Close()
		for _, id := range gone {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sites WHERE id=?`, id); err != nil {
				return err
			}
		}
		removed = len(gone)
		return nil
	})
	return added, removed, err
}

package sites

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/jobs"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// DatabaseView is one row on the Databases page.
type DatabaseView struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	System     bool   `json:"system"`
	Managed    bool   `json:"managed"` // created by Layte: can be dropped / password reset
	User       string `json:"user,omitempty"`
	SiteID     int64  `json:"site_id,omitempty"`
	SiteDomain string `json:"site_domain,omitempty"`
	WordPress  bool   `json:"wordpress,omitempty"`
	Linked     bool   `json:"linked,omitempty"` // existing database linked to an adopted site
}

// ListDatabases merges the server's databases with Layte's records.
func (s *Service) ListDatabases(ctx context.Context, actor agent.Actor) (engine string, out []DatabaseView, err error) {
	var res struct {
		Engine    string           `json:"engine"`
		Databases []actions.DBInfo `json:"databases"`
	}
	if err := s.Agent.Call(ctx, "db.list", actor, nil, &res); err != nil {
		return "", nil, err
	}
	owned, err := s.Store.ListDatabases(ctx)
	if err != nil {
		return "", nil, err
	}
	sites, err := s.Store.ListSites(ctx)
	if err != nil {
		return "", nil, err
	}
	byID := map[int64]store.Site{}
	for _, x := range sites {
		byID[x.ID] = x
	}
	byName := map[string]store.Database{}
	for _, d := range owned {
		byName[d.Name] = d
	}
	out = []DatabaseView{}
	for _, d := range res.Databases {
		v := DatabaseView{Name: d.Name, Size: d.Size, System: d.System}
		if o, ok := byName[d.Name]; ok {
			v.Managed, v.User, v.SiteID, v.Linked = true, o.User, o.SiteID, o.Linked
			if site, ok := byID[o.SiteID]; ok {
				v.SiteDomain, v.WordPress = site.Domain, site.WordPress
			}
		}
		out = append(out, v)
	}
	return res.Engine, out, nil
}

// SiteDatabaseView is one row on a site's Database tab.
type SiteDatabaseView struct {
	DatabaseView
	InUse bool `json:"in_use"` // the site's own config names it
	// Main: made with the site, and Layte can't tell what the site uses.
	Main    bool `json:"main"`
	CanDrop bool `json:"can_drop"`
}

// SiteDatabases is a site's Database tab.
type SiteDatabases struct {
	Engine    string             `json:"engine"`
	Databases []SiteDatabaseView `json:"databases"`
	// For site logins: how many databases all their sites have, how many they
	// may have (0 = no limit), and what new names must start with.
	Used       int    `json:"used"`
	Limit      int    `json:"limit"`
	NamePrefix string `json:"name_prefix"`
}

// SiteDatabases lists a site's databases. owner is the site login that asks
// (nil: an admin).
func (s *Service) SiteDatabases(ctx context.Context, actor agent.Actor, site store.Site, owner *store.User) (SiteDatabases, error) {
	engine, all, err := s.ListDatabases(ctx, actor)
	if err != nil {
		return SiteDatabases{}, err
	}
	out := SiteDatabases{Engine: engine, Databases: []SiteDatabaseView{}}
	var conf siteDatabase
	if site.Managed || site.Adopted {
		if conf, err = s.configDatabase(ctx, actor, site); err != nil {
			// The list still helps; dropping checks again and refuses.
			s.Log().Warn("read the site's database config", "site", site.Domain, "err", err)
		}
	}
	for _, d := range all {
		if d.SiteID != site.ID {
			continue
		}
		v := SiteDatabaseView{DatabaseView: d, InUse: d.Name == conf.name, Main: conf.name == "" && d.Name == site.DBName}
		v.WordPress = site.WordPress && (v.InUse || conf.name == "")
		v.CanDrop = dropRefused(d.Name, d.Linked, site, conf) == nil
		out.Databases = append(out.Databases, v)
	}
	if owner != nil {
		out.Limit = owner.MaxDatabases()
		if out.Used, err = s.Store.CountAccountDatabases(ctx, owner.SiteID); err != nil {
			return out, err
		}
		if out.NamePrefix, err = s.databasePrefix(ctx, *owner); err != nil {
			return out, err
		}
	}
	return out, nil
}

// databasePrefix is what the names of a site login's databases start with:
// its Linux user. It keeps logins out of each other's names.
func (s *Service) databasePrefix(ctx context.Context, owner store.User) (string, error) {
	main, err := s.Store.SiteByID(ctx, owner.SiteID)
	if err != nil {
		return "", err
	}
	base := dbIdent(main.SystemUser)
	return base[:min(len(base), 20)] + "_", nil // leaves room for a name (32 at most)
}

// checkDatabaseLimit refuses one more database once a site login has as many
// as it may have. Hold dbMu until the new one is recorded.
func (s *Service) checkDatabaseLimit(ctx context.Context, owner store.User) error {
	n, err := s.Store.CountAccountDatabases(ctx, owner.SiteID)
	if err != nil {
		return err
	}
	if n >= owner.MaxDatabases() {
		return conflict("limit_reached", "this account may have %d databases and has %d; drop one you don't need, or ask your admin for more", owner.MaxDatabases(), n)
	}
	return nil
}

// CreateDatabase creates a database plus a user of the same name and returns
// the generated password (shown once, never stored). owner is the site login
// that asks, held to its limit and name prefix (nil: an admin).
func (s *Service) CreateDatabase(ctx context.Context, actor agent.Actor, name string, siteID int64, owner *store.User) (string, error) {
	if err := validate.DBIdent(name); err != nil {
		return "", badRequest("%v", err)
	}
	if owner != nil {
		prefix, err := s.databasePrefix(ctx, *owner)
		if err != nil {
			return "", err
		}
		if !strings.HasPrefix(name, prefix) || name == prefix {
			return "", badRequest("the name must start with %s, like %sstaging", prefix, prefix)
		}
	}
	if slices.Contains([]string{"mysql", "sys", "information_schema", "performance_schema"}, name) {
		return "", badRequest("%s is a system database name", name)
	}
	if siteID > 0 {
		site, err := s.Store.SiteByID(ctx, siteID)
		if err != nil {
			return "", badRequest("no such site")
		}
		if !site.Managed && !site.Adopted {
			return "", conflict("site_unmanaged", "databases can only be linked to sites created or adopted by Layte Panel")
		}
		if site.Status == "creating" || site.Status == "deleting" {
			return "", conflict("site_busy", "%s is busy (%s)", site.Domain, site.Status)
		}
	}
	s.dbMu.Lock()
	defer s.dbMu.Unlock()
	if owner != nil {
		if err := s.checkDatabaseLimit(ctx, *owner); err != nil {
			return "", err
		}
	}
	// freeDBName also knows the names of sites that are still being created.
	if free, err := s.freeDBName(ctx, name); err != nil {
		return "", err
	} else if free != name {
		return "", conflict("db_exists", "database %s already exists", name)
	}
	pw := randomPassword()
	if err := s.Agent.Call(ctx, "db.create", actor, actions.DBCreateParams{Name: name, User: name, Password: pw}, nil); err != nil {
		if agent.IsCode(err, agent.CodeInvalidParams) {
			return "", conflict("db_exists", "a database or MySQL user named %s already exists", name)
		}
		return "", err
	}
	if err := s.Store.AddDatabase(context.WithoutCancel(ctx), store.Database{Name: name, User: name, SiteID: siteID}); err != nil {
		return "", err
	}
	return pw, nil
}

// managedDB loads a Layte database and its site (if any).
func (s *Service) managedDB(ctx context.Context, name string) (store.Database, *store.Site, error) {
	db, err := s.Store.DatabaseByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return db, nil, conflict("db_unmanaged", "%s wasn't created by Layte Panel, so it is read-only here", name)
	}
	if err != nil {
		return db, nil, err
	}
	if db.SiteID > 0 {
		if site, err := s.Store.SiteByID(ctx, db.SiteID); err == nil {
			return db, &site, nil
		}
	}
	return db, nil, nil
}

// dropRefused says why a site's database can't be dropped (nil: it can).
func dropRefused(name string, linked bool, site store.Site, conf siteDatabase) error {
	switch {
	case linked:
		return conflict("db_linked", "%s wasn't created by Layte Panel; unlink it instead", name)
	case !site.Managed && !site.Adopted:
		return conflict("site_unmanaged", "%s is read-only here", site.Domain)
	case conf.uses(name):
		return conflict("db_in_use", "%s's %s names %s; point the site to another database first, or delete the site with its databases", site.Domain, conf.named, name)
	case conf.name == "" && name == site.DBName:
		return conflict("db_in_use", "%s is the main database of %s; delete the site (with its databases) instead", name, site.Domain)
	}
	return nil
}

// usedBySibling refuses if another site of the same account names the
// database in its config.
func (s *Service) usedBySibling(ctx context.Context, actor agent.Actor, name string, site store.Site) error {
	sites, err := s.Store.SitesForAccount(ctx, cmp.Or(site.ParentSiteID, site.ID))
	if err != nil {
		return err
	}
	for _, x := range sites {
		if x.ID == site.ID || (!x.Managed && !x.Adopted) {
			continue
		}
		conf, err := s.configDatabase(ctx, actor, x)
		if err != nil {
			return err
		}
		if conf.uses(name) {
			return conflict("db_in_use", "%s's %s names %s; point that site to another database first", x.Domain, conf.named, name)
		}
	}
	return nil
}

// DropDatabase drops a Layte database: one without a site, or one its site
// doesn't use (a spare).
func (s *Service) DropDatabase(ctx context.Context, actor agent.Actor, name, confirm string) error {
	db, site, err := s.managedDB(ctx, name)
	if err != nil {
		return err
	}
	if db.Linked {
		return conflict("db_linked", "%s wasn't created by Layte Panel; unlink it instead", name)
	}
	var conf siteDatabase
	if site != nil {
		if site.Status == "creating" || site.Status == "deleting" {
			return conflict("site_busy", "%s is busy (%s)", site.Domain, site.Status)
		}
		if conf, err = s.configDatabase(ctx, actor, *site); err != nil {
			return err
		}
		if err := dropRefused(name, db.Linked, *site, conf); err != nil {
			return err
		}
		if err := s.usedBySibling(ctx, actor, name, *site); err != nil {
			return err
		}
	}
	if confirm != name {
		return badRequest("type the database name (%s) to confirm", name)
	}
	if err := s.Agent.Call(ctx, "db.drop", actor, actions.DBDropParams{Name: db.Name, User: db.User}, nil); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx) // it's gone: the records must follow
	if site != nil && site.DBName == name {
		// The site was switched to another database; that one is its own now.
		own, err := s.Store.DatabaseByName(ctx, conf.name)
		if err != nil || own.SiteID != site.ID {
			own = store.Database{}
		}
		if err := s.Store.SetSiteDatabase(ctx, site.ID, own.Name, own.User); err != nil {
			return err
		}
	}
	return s.Store.RemoveDatabase(ctx, name)
}

// ResetDBPassword sets a new random password and returns it (shown once).
// For the database a WordPress site uses (created or adopted) wp-config.php
// is updated in the same step and the site must keep answering, or both are
// put back. Other linked databases are refused: their app's config holds the
// password.
func (s *Service) ResetDBPassword(ctx context.Context, actor agent.Actor, name string) (string, error) {
	db, site, err := s.managedDB(ctx, name)
	if err != nil {
		return "", err
	}
	if site != nil && site.WordPress && (site.Managed || site.Adopted) {
		conf, err := s.configDatabase(ctx, actor, *site)
		if err != nil {
			return "", err
		}
		if conf.name == "" || conf.name == name {
			return s.resetWPPassword(ctx, actor, db, *site)
		}
	}
	if db.Linked {
		return "", conflict("db_linked", "%s wasn't created by Layte Panel; its app's config holds the password, so it can't be reset here", name)
	}
	pw := randomPassword()
	if err := s.Agent.Call(ctx, "db.password_reset", actor, actions.DBPasswordParams{User: db.User, Password: pw}, nil); err != nil {
		return "", err
	}
	return pw, nil
}

// dumpTarget loads a Layte database and the active Layte site it belongs to.
// Dumps are written to (and read from) that site's tmp/ folder.
func (s *Service) dumpTarget(ctx context.Context, name string) (store.Database, store.Site, error) {
	db, site, err := s.managedDB(ctx, name)
	if err != nil {
		return db, store.Site{}, err
	}
	if site == nil {
		return db, store.Site{}, conflict("db_no_site", "%s isn't linked to a site; export and import use the site's tmp/ folder", name)
	}
	if !site.Adopted {
		if err := s.requireManagedActive(*site); err != nil {
			return db, *site, err
		}
	} else if site.Status != "active" {
		return db, *site, conflict("site_busy", "%s is %s", site.Domain, site.Status)
	}
	return db, *site, nil
}

// ExportDatabase starts a job that dumps the database to the site's tmp/
// folder. The job result has the file's path (relative to the site folder).
func (s *Service) ExportDatabase(ctx context.Context, actor agent.Actor, name string) (string, error) {
	db, site, err := s.dumpTarget(ctx, name)
	if err != nil {
		return "", err
	}
	params := actions.DBExportParams{Database: db.Name, Domain: site.Domain, Username: site.SystemUser, WebRoot: adoptedRoot(site)}
	return s.startDBJob("db.export", site, actor, func(ctx context.Context, j *jobs.Job) error {
		j.Step("Export " + db.Name + " to tmp/")
		var out actions.DumpFile
		if err := s.longCall(ctx, 30*time.Minute, "db.export", actor, params, &out); err != nil {
			return err
		}
		j.Log("Saved %s (%d bytes). Download it from the Database or Files tab.", out.Path, out.Size)
		j.SetResult(map[string]any{"site_id": site.ID, "path": out.Path, "size": out.Size})
		return nil
	})
}

// ImportDatabase starts a job that runs a .sql file from the site's tmp/
// folder into the database. confirm must be the database name: an import
// overwrites the tables the file contains.
func (s *Service) ImportDatabase(ctx context.Context, actor agent.Actor, name, path, confirm string) (string, error) {
	db, site, err := s.dumpTarget(ctx, name)
	if err != nil {
		return "", err
	}
	params := actions.DBImportParams{Database: db.Name, Domain: site.Domain, Username: site.SystemUser, WebRoot: adoptedRoot(site), Path: path}
	if err := params.Validate(); err != nil {
		return "", badRequest("%v", err)
	}
	if confirm != db.Name {
		return "", badRequest("type the database name (%s) to confirm", db.Name)
	}
	return s.startDBJob("db.import", site, actor, func(ctx context.Context, j *jobs.Job) error {
		j.Step("Import " + path + " into " + db.Name)
		if err := s.longCall(ctx, 30*time.Minute, "db.import", actor, params, nil); err != nil {
			return err
		}
		j.SetResult(map[string]any{"site_id": site.ID, "path": path})
		return nil
	})
}

func (s *Service) startDBJob(kind string, site store.Site, actor agent.Actor, fn func(context.Context, *jobs.Job) error) (string, error) {
	jobID, err := s.Jobs.Start(kind, site.ID, actor.UserID, fn)
	if errors.Is(err, jobs.ErrSiteBusy) {
		return "", conflict("site_busy", "another job is running for %s", site.Domain)
	}
	return jobID, err
}

// adoptedRoot is the web root agent actions need for an adopted site ("" otherwise).
func adoptedRoot(site store.Site) string {
	if site.Adopted {
		return site.RootPath
	}
	return ""
}

// LinkDatabase links an existing database on the server (not created by
// Layte) to an adopted site, so it can be exported and imported there. It is
// never dropped and its password is never reset.
func (s *Service) LinkDatabase(ctx context.Context, actor agent.Actor, site store.Site, name string) error {
	if !site.Adopted {
		return conflict("site_not_adopted", "only adopted sites link existing databases; Layte sites create their own")
	}
	if err := validate.DBIdent(name); err != nil {
		return badRequest("%v", err)
	}
	if _, err := s.Store.DatabaseByName(ctx, name); err == nil {
		return conflict("db_taken", "%s is already managed or linked", name)
	}
	_, dbs, err := s.ListDatabases(ctx, actor)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(dbs, func(d DatabaseView) bool { return d.Name == name })
	if i < 0 {
		return &Error{Status: 404, Code: "not_found", Message: "no database " + name + " on this server"}
	}
	if dbs[i].System {
		return badRequest("%s is a system database", name)
	}
	// WordPress: wp-config.php says which database (and user) the site uses.
	user := ""
	if site.WordPress {
		cfg, ok, err := s.readWPConfig(ctx, actor, site)
		if err != nil {
			return err
		}
		if ok && cfg.Name != "" && cfg.Name != name {
			return conflict("db_mismatch", "wp-config.php uses the database %s, not %s", cfg.Name, name)
		}
		if ok && cfg.Name == name {
			user = cfg.User
		}
	}
	return s.Store.AddDatabase(ctx, store.Database{Name: name, User: user, SiteID: site.ID, Linked: true})
}

// UnlinkDatabase forgets a linked database. The database itself stays.
func (s *Service) UnlinkDatabase(ctx context.Context, name string) error {
	db, err := s.Store.DatabaseByName(ctx, name)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !db.Linked) {
		return conflict("db_not_linked", "%s isn't a linked database", name)
	}
	if err != nil {
		return err
	}
	return s.Store.RemoveDatabase(ctx, name)
}

// resetWPPassword changes a WordPress site's database password together with
// its wp-config.php (agent action db.wp_password).
func (s *Service) resetWPPassword(ctx context.Context, actor agent.Actor, db store.Database, site store.Site) (string, error) {
	if site.Status != "active" {
		return "", conflict("site_busy", "%s is %s", site.Domain, site.Status)
	}
	if db.User == "" {
		return "", conflict("db_user_unknown", "Layte doesn't know which MySQL user %s uses; unlink and link the database again", db.Name)
	}
	pw := randomPassword()
	params := actions.WPDBPasswordParams{Database: db.Name, User: db.User, Domain: site.Domain, Username: site.SystemUser, WebRoot: adoptedRoot(site), Password: pw}
	if err := s.longCall(ctx, 2*time.Minute, "db.wp_password", actor, params, nil); err != nil {
		if agent.IsCode(err, agent.CodeInvalidParams) || agent.IsCode(err, "site_check_failed") {
			return "", conflict("db_password_refused", "%s", agentMessage(err))
		}
		return "", err
	}
	return pw, nil
}

// agentMessage is the agent's user-facing error message.
func agentMessage(err error) string {
	var ae *agent.Error
	if errors.As(err, &ae) {
		return ae.Message
	}
	return err.Error()
}

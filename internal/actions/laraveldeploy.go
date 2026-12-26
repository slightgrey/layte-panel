package actions

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// Deploying a Laravel site from a Git repository:
//
//	deploy.fetch    clones it into releases/<id>
//	laravel.build   runs Composer, and npm if there are assets to build
//	laravel.deploy  swaps it with the project in the site's folder
//	deploy.clean    deletes what is left of releases/<id>
//
// The project stays where it always is, the site's folder, so nginx, PHP and
// cron need no change. Its .env and storage/ belong to the site, not to a
// version: a deploy never touches them.

const (
	// LaravelDeployTimeout leaves time for long migrations.
	LaravelDeployTimeout = 20 * time.Minute
	artisanTimeout       = 10 * time.Minute
	// laravelAside is where the live version waits until the new one works.
	laravelAside = releasesDir + "/replaced"
	phpDirs      = "/usr/local/lib/layte/php"
)

// opcacheWait: PHP-FPM looks for changed files every 2 seconds
// (opcache.revalidate_freq). Until then it may run the code it remembers, so
// the new version isn't shown, or checked, before that. (Tests: 0.)
var opcacheWait = 2500 * time.Millisecond

// laravelKeep are the names in the site's folder that aren't part of a version.
var laravelKeep = []string{".env", "storage", "logs", "tmp", releasesDir, ".git", "node_modules"}

// laravelCaches hold a version's own settings and paths, so they can't move
// to another folder or time.
var laravelCaches = []string{"bootstrap/cache/config.php", "bootstrap/cache/routes-v7.php", "bootstrap/cache/events.php"}

// laravelAssets is what Laravel's Vite build leaves. A repository that has it
// doesn't need the build.
const laravelAssets = "public/build/manifest.json"

// phpDir holds a link called php to one PHP version: build tools (Wayfinder,
// for example) run "php", which is the server's default version otherwise.
func phpDir(version string) string { return phpDirs + "/" + version }

func (d Deps) ensurePHPDir(version string) error {
	link := phpDir(version) + "/php"
	if ok, _ := d.FS.Exists(link); ok {
		return nil
	}
	if err := d.FS.MkdirAll(phpDir(version), 0o755); err != nil {
		return err
	}
	return d.FS.Symlink(phpBin(version), link)
}

// LaravelBuildParams get the project in Dir (see ReleaseDir) ready to run.
type LaravelBuildParams struct {
	AppRef
	PHPVersion string `json:"php_version"`
	Node       string `json:"node"`
	Dir        string `json:"dir"`
	Limited    bool   `json:"limited,omitempty"`
}

func (p LaravelBuildParams) Validate() error {
	_, err := nodeRelease(p.Node)
	return errors.Join(p.AppRef.Validate(), validate.PHPVersion(p.PHPVersion, []string{p.PHPVersion}), err, validReleaseDir(p.Dir))
}

func (d Deps) laravelBuild(ctx context.Context, _ agent.Actor, p LaravelBuildParams) (any, error) {
	l, err := d.laravelSite(p.Domain, p.Username, p.PHPVersion)
	if err != nil {
		return nil, err
	}
	release, err := nodeRelease(p.Node)
	if err != nil {
		return nil, err
	}
	typeOf := func(name string) string { return d.siteFileType(ctx, l.site, name) }
	if typeOf(p.Dir) != "dir" {
		return AppResult{Reason: "the repository has no such subfolder"}, nil
	}
	for _, f := range []string{"artisan", "composer.json", "public/index.php"} {
		if typeOf(p.Dir+"/"+f) != "file" {
			return AppResult{Reason: "this isn't a Laravel project: there is no " + f + " in the repository (or its subfolder)"}, nil
		}
	}
	if typeOf(p.Dir+"/public") != "dir" {
		return AppResult{Reason: "public in the repository is a link; it must be a folder"}, nil
	}
	if typeOf(".env") != "file" {
		return AppResult{Reason: "there is no .env in the site's folder; Laravel's settings are in it"}, nil
	}
	if !buildMu.TryLock() {
		return nil, errBuildBusy
	}
	defer buildMu.Unlock()
	phar, err := d.Composer.Ensure(ctx)
	if err != nil {
		return nil, err
	}
	// The history isn't needed any more.
	d.siteFile(ctx, l.site, fileops.Request{Op: "delete", Path: strings.Join(strings.Split(p.Dir, "/")[:2], "/") + "/.git"})

	// Composer and Vite start or read the project, so they need its settings;
	// auth.json has the site's logins for paid packages.
	for _, f := range []string{".env", "auth.json"} {
		if typeOf(f) != "file" {
			continue
		}
		if err := l.copyPrivate(ctx, f, p.Dir+"/"+f); err != nil {
			return nil, err
		}
	}

	defer d.siteFile(context.WithoutCancel(ctx), l.site, fileops.Request{Op: "delete", Path: "tmp/composer"})
	run := sandboxRun{unit: buildUnit, dir: p.Dir, limited: p.Limited, timeout: AppBuildTimeout}
	res, err := l.sandboxed(ctx, run, phar, "install", "--no-dev", "--prefer-dist", "--optimize-autoloader", "--no-interaction", "--no-progress", "--no-ansi")
	if err != nil {
		return nil, fmt.Errorf("composer install: %w", err)
	}
	if !res.OK {
		res.Reason = "Composer couldn't install the packages: " + res.Reason
		return res, nil
	}

	if d.readPackage(ctx, l.site, p.Dir).Scripts["build"] == "" || typeOf(p.Dir+"/"+laravelAssets) == "file" {
		return AppResult{OK: true}, nil
	}
	nodeMu.Lock()
	err = d.Node.Ensure(ctx, release)
	nodeMu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := d.ensurePHPDir(p.PHPVersion); err != nil {
		return nil, err
	}
	res, err = d.buildProject(ctx, build{site: l.site, dir: p.Dir, node: release.Version, limited: p.Limited, php: p.PHPVersion}, true)
	if err != nil || !res.OK {
		res.Output = l.mask(ctx, res.Output)
		return res, err
	}
	// Only the build needed them, and they are most of the project's size.
	d.siteFile(ctx, l.site, fileops.Request{Op: "delete", Path: p.Dir + "/node_modules"})
	return AppResult{OK: true}, nil
}

// copyPrivate copies a small file inside the site's folder; only the site's
// user can read the copy.
func (l laravelSite) copyPrivate(ctx context.Context, from, to string) error {
	resp, err := l.file(ctx, fileops.Request{Op: "read", Path: from})
	if err != nil {
		return err
	}
	if resp.Size > int64(len(resp.Data)) {
		return fmt.Errorf("%s is too large", from)
	}
	l.file(ctx, fileops.Request{Op: "delete", Path: to}) // or it would keep its permissions
	_, err = l.file(ctx, fileops.Request{Op: "write", Path: to, Chunk: resp.Data, Final: true, Private: true})
	return err
}

// sandboxed runs the site's PHP in the sandbox builds get. b says where; the
// output goes to logs/deploy.log.
func (l laravelSite) sandboxed(ctx context.Context, b sandboxRun, args ...string) (AppResult, error) {
	dir := l.site.Dir()
	b.site, b.memoryMB = l.site, l.d.buildMemoryMB()
	b.env = []string{
		"HOME=" + dir, "TMPDIR=" + dir + "/tmp", "PATH=/usr/local/bin:/usr/bin:/bin",
		"COMPOSER_HOME=" + dir + "/tmp/composer", "COMPOSER_CACHE_DIR=" + dir + "/tmp/composer/cache",
		"LARAVEL_STORAGE_PATH=" + dir + "/storage",
	}
	res, err := l.d.runInSandbox(ctx, b, append([]string{phpBin(l.site.PHPVersion)}, args...)...)
	res.Output = l.mask(ctx, res.Output)
	return res, err
}

// secretEnvRe matches the .env lines whose value must not leave the server.
var secretEnvRe = regexp.MustCompile(`(?mi)^[ \t]*[A-Z0-9_]*(?:PASSWORD|SECRET|KEY|TOKEN|DSN|_URL)[A-Z0-9_]*[ \t]*=[ \t]*["']?([^"'\r\n]{6,})`)

// mask hides the values of the .env's passwords and keys in a program's output.
func (l laravelSite) mask(ctx context.Context, lines []string) []string {
	if len(lines) == 0 {
		return lines
	}
	resp, err := l.file(ctx, fileops.Request{Op: "read", Path: ".env"})
	if err != nil {
		return lines
	}
	out := slices.Clone(lines)
	for _, m := range secretEnvRe.FindAllSubmatch(resp.Data, -1) {
		v := strings.TrimSpace(string(m[1]))
		if v == "" || strings.Contains(string(m[0]), "APP_URL") {
			continue
		}
		for i := range out {
			out[i] = strings.ReplaceAll(out[i], v, "***")
		}
	}
	return out
}

// LaravelDeployParams: Op publish puts the project in Dir live; rollback
// swaps the live version with the one before it.
type LaravelDeployParams struct {
	AppRef
	PHPVersion string `json:"php_version"`
	Op         string `json:"op"`
	Dir        string `json:"dir,omitempty"`
	// StarterDB is the site's database if this is its first deploy: the empty
	// tables of the project Layte created make way for the repository's own.
	StarterDB string `json:"starter_db,omitempty"`
	SSL       bool   `json:"ssl,omitempty"`
	Limited   bool   `json:"limited,omitempty"`
}

func (p LaravelDeployParams) Validate() error {
	err := errors.Join(p.AppRef.Validate(), validate.PHPVersion(p.PHPVersion, []string{p.PHPVersion}))
	if p.StarterDB != "" {
		err = errors.Join(err, validate.DBIdent(p.StarterDB))
	}
	switch p.Op {
	case "publish":
		return errors.Join(err, validReleaseDir(p.Dir))
	case "rollback":
		return err
	}
	return fmt.Errorf("unknown operation %q", p.Op)
}

// laravelLive is one change of the live version.
type laravelLive struct {
	laravelSite
	p      LaravelDeployParams
	next   string   // the folder of the version to put live
	cached bool     // the live version runs with cached settings
	added  []string // what next had and the old version didn't
	wiped  bool     // the starter's tables were dropped
}

func (d Deps) laravelDeploy(ctx context.Context, _ agent.Actor, p LaravelDeployParams) (any, error) {
	l, err := d.laravelSite(p.Domain, p.Username, p.PHPVersion)
	if err != nil {
		return nil, err
	}
	// Once started it finishes, or goes back, even if the caller goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), LaravelDeployTimeout)
	defer cancel()

	v := laravelLive{laravelSite: l, p: p, next: p.Dir}
	if p.Op == "rollback" {
		v.next = staticPrevious
	}
	exists := func(name string) bool { return d.siteFileType(ctx, l.site, name) != "" }
	if d.siteFileType(ctx, l.site, v.next) != "dir" {
		return nil, agent.Errorf(agent.CodeNotFound, "there is no version to put live")
	}
	if exists(laravelAside) { // left by a deploy that was cut off
		if _, err := l.file(ctx, fileops.Request{Op: "delete", Path: laravelAside}); err != nil {
			return nil, err
		}
	}
	for _, f := range laravelCaches {
		if exists(v.next + "/" + f) {
			if _, err := l.file(ctx, fileops.Request{Op: "delete", Path: v.next + "/" + f}); err != nil {
				return nil, err
			}
		}
	}
	v.cached = exists(laravelCaches[0])
	before := v.status(ctx)
	wasDown := exists("storage/framework/down")

	var out AppResult
	note := func(format string, args ...any) { out.Notes = append(out.Notes, fmt.Sprintf(format, args...)) }
	if !wasDown {
		if res, err := v.artisan(ctx, "down", "--retry=15"); err != nil || !res.OK {
			note("Laravel's maintenance page couldn't be turned on (the version that was live may be broken).")
		}
	}
	up := func() {
		if wasDown {
			return
		}
		time.Sleep(opcacheWait)
		if res, err := v.artisan(ctx, "up"); err != nil || !res.OK {
			for _, f := range []string{"down", "maintenance.php"} {
				l.file(ctx, fileops.Request{Op: "delete", Path: "storage/framework/" + f})
			}
		}
	}
	if err := v.swap(ctx); err != nil {
		up()
		return nil, err
	}
	// back undoes the swap; res says why.
	back := func(res AppResult) (AppResult, error) {
		res.OK, res.Notes = false, out.Notes
		if err := v.undo(ctx); err != nil {
			return res, fmt.Errorf("%s, and the previous version couldn't be put back: %w", res.Reason, err)
		}
		up()
		res.Reason += " (the previous version is live again)"
		return res, nil
	}

	res, err := v.prepare(ctx, note)
	if err != nil {
		res.Reason = err.Error()
	}
	if err != nil || !res.OK {
		return back(res)
	}
	up()
	answers := func(status int) bool { return status > 0 && status < 500 }
	after := v.status(ctx)
	for i := 0; i < 3 && answers(before) && !answers(after); i++ { // a busy server may need a moment
		time.Sleep(opcacheWait)
		after = v.status(ctx)
	}
	switch {
	case answers(before) && !answers(after):
		reason := fmt.Sprintf("the new version's home page answers with an error (HTTP %d)", after)
		if after == 0 {
			reason = "the new version's home page doesn't answer"
		}
		return back(AppResult{Reason: reason + "; see storage/logs/laravel.log on the Logs tab"})
	case wasDown:
		note("The site was in maintenance mode, and still is. To end it, run php artisan up, or delete down and maintenance.php in storage/framework/ on the Files tab.")
	case !answers(after):
		note("Warning: the home page doesn't work (HTTP %d), as before this deploy. See storage/logs/laravel.log on the Logs tab.", after)
	}

	// Now the version it replaced is the previous one.
	if exists(staticPrevious) {
		if _, err := l.file(ctx, fileops.Request{Op: "delete", Path: staticPrevious}); err != nil {
			return nil, fmt.Errorf("the new version is live, but the one before it couldn't be kept: %w", err)
		}
	}
	if _, err := l.file(ctx, fileops.Request{Op: "rename", Path: laravelAside, To: staticPrevious}); err != nil {
		return nil, fmt.Errorf("the new version is live, but the one before it couldn't be kept: %w", err)
	}
	out.OK, out.HTTPStatus = true, after
	return out, nil
}

func (v *laravelLive) status(ctx context.Context) int {
	n, _ := v.d.siteStatus(ctx, DiscoveredSite{Domain: v.site.Domain, SSL: v.p.SSL})
	return n
}

func (v *laravelLive) artisan(ctx context.Context, args ...string) (AppResult, error) {
	run := sandboxRun{unit: "layte-artisan-" + v.site.Domain + ".service", limited: v.p.Limited, timeout: artisanTimeout}
	return v.sandboxed(ctx, run, append([]string{"artisan", "--no-ansi", "--no-interaction"}, args...)...)
}

// swap puts next in the site's folder, and what was there in laravelAside.
func (v *laravelLive) swap(ctx context.Context) error {
	resp, err := v.file(ctx, fileops.Request{Op: "swap", Path: v.next, To: laravelAside, Keep: laravelKeep})
	if err != nil {
		return err
	}
	for _, e := range resp.Entries {
		v.added = append(v.added, e.Name)
	}
	return v.moveSQLite(ctx, laravelAside)
}

// moveSQLite brings SQLite databases along from the version in dir: Laravel
// keeps them in database/, but they are the site's data.
func (v *laravelLive) moveSQLite(ctx context.Context, dir string) error {
	resp, err := v.file(ctx, fileops.Request{Op: "list", Path: dir + "/database"})
	if err != nil {
		return nil // no such folder
	}
	for _, e := range resp.Entries {
		if e.Type != "file" || !strings.Contains(e.Name, ".sqlite") {
			continue
		}
		to := "database/" + e.Name
		if v.d.siteFileType(ctx, v.site, to) != "" {
			if _, err := v.file(ctx, fileops.Request{Op: "delete", Path: to}); err != nil {
				return err
			}
		}
		if _, err := v.file(ctx, fileops.Request{Op: "rename", Path: path.Join(dir, "database", e.Name), To: to}); err != nil {
			return err
		}
	}
	return nil
}

// prepare gets the version that was just swapped in ready for visitors.
func (v *laravelLive) prepare(ctx context.Context, note func(string, ...any)) (AppResult, error) {
	step := func(failed string, args ...string) (AppResult, error) {
		res, err := v.artisan(ctx, args...)
		if err == nil && !res.OK {
			res.Reason = failed + ": " + res.Reason
		}
		return res, err
	}
	// --force: replace a link that came with the repository.
	if res, err := v.artisan(ctx, "storage:link", "--force"); err != nil || !res.OK {
		note("Warning: the link from public/storage to storage/app/public couldn't be made.")
	}
	// Compiled views are in storage/, which the versions share.
	if res, err := step("the project doesn't start", "view:clear"); err != nil || !res.OK {
		return res, err
	}
	if v.p.Op == "publish" {
		if v.p.StarterDB != "" {
			tables, err := v.d.starterTables(ctx, v.p.StarterDB)
			if err != nil {
				return AppResult{}, err
			}
			if len(tables) > 0 {
				if err := v.d.dropTables(ctx, v.p.StarterDB, tables); err != nil {
					return AppResult{}, err
				}
				v.wiped = true
				note("The empty tables of the project Layte created were replaced by your project's.")
			}
		}
		if res, err := step("the migrations failed", "migrate", "--force"); err != nil || !res.OK {
			return res, err
		}
	}
	if v.cached {
		return step("caching the settings and routes failed", "optimize")
	}
	return AppResult{OK: true}, nil
}

// undo puts the replaced version back. Migrations that ran stay, except on
// tables that held nothing.
func (v *laravelLive) undo(ctx context.Context) error {
	if _, err := v.file(ctx, fileops.Request{Op: "swap", Path: laravelAside, To: v.next, Keep: laravelKeep}); err != nil {
		return err
	}
	if err := v.moveSQLite(ctx, v.next); err != nil {
		return err
	}
	for _, name := range v.added {
		if _, err := v.file(ctx, fileops.Request{Op: "rename", Path: name, To: v.next + "/" + name}); err != nil {
			return err
		}
	}
	if v.wiped {
		// Whatever is there now, this deploy made.
		tables, err := v.d.tables(ctx, v.p.StarterDB)
		if err != nil {
			return err
		}
		if err := v.d.dropTables(ctx, v.p.StarterDB, tables); err != nil {
			return err
		}
		if res, err := v.artisan(ctx, "migrate", "--force"); err != nil || !res.OK {
			return fmt.Errorf("its tables couldn't be made again: %s", errors.Join(err, errors.New(res.Reason)))
		}
	}
	v.artisan(ctx, "view:clear")
	return nil
}

// newProjectTables are what the first migrations of a new Laravel project make.
// The ones marked true must be empty for the project to count as unused; the
// others fill up by themselves.
var newProjectTables = map[string]bool{
	"users": true, "password_reset_tokens": true, "jobs": true, "job_batches": true, "failed_jobs": true,
	"migrations": false, "sessions": false, "cache": false, "cache_locks": false,
}

// starterTables lists a database's tables if they are those of a new Laravel
// project and nothing else: no other table, and no data in them. Otherwise
// it returns none.
func (d Deps) starterTables(ctx context.Context, db string) ([]string, error) {
	tables, err := d.tables(ctx, db)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(tables, "users") || !slices.Contains(tables, "migrations") {
		return nil, nil
	}
	var used []string
	for _, t := range tables {
		mustBeEmpty, known := newProjectTables[t]
		if !known {
			return nil, nil
		}
		if mustBeEmpty {
			used = append(used, fmt.Sprintf("EXISTS(SELECT 1 FROM `%s`.`%s`)", db, t))
		}
	}
	out, err := d.mysqlQuery(ctx, "SELECT "+strings.Join(used, " OR ")+";\n")
	if err != nil || strings.TrimSpace(out) != "0" {
		return nil, err
	}
	return tables, nil
}

func (d Deps) tables(ctx context.Context, db string) ([]string, error) {
	if err := validate.DBIdent(db); err != nil {
		return nil, err
	}
	out, err := d.mysqlQuery(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = '"+db+"' ORDER BY table_name;\n")
	return strings.Fields(out), err
}

var tableNameRe = regexp.MustCompile(`^[A-Za-z0-9_$-]{1,64}$`)

func (d Deps) dropTables(ctx context.Context, db string, tables []string) error {
	if err := validate.DBIdent(db); err != nil || len(tables) == 0 {
		return err
	}
	names := make([]string, len(tables))
	for i, t := range tables {
		if !tableNameRe.MatchString(t) {
			return fmt.Errorf("unexpected table name %q", t)
		}
		names[i] = fmt.Sprintf("`%s`.`%s`", db, t)
	}
	return d.mysql(ctx, "SET FOREIGN_KEY_CHECKS = 0;\nDROP TABLE IF EXISTS "+strings.Join(names, ", ")+";\n")
}

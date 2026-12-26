package actions

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/system"
	"github.com/slightgrey/layte-panel/internal/templates"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// Composer is pinned to one release and verified by SHA-256 before use. To
// upgrade: take the new version's sum from
// https://getcomposer.org/download/<version>/composer.phar.sha256sum, check
// it against the .phar of the GitHub release, and update both constants.
const composerVersion = "2.11.4"

var composer = pinned{
	name: "Composer",
	url:  "https://getcomposer.org/download/" + composerVersion + "/composer.phar",
	path: "/usr/local/lib/layte/composer-" + composerVersion + ".phar",
	sum:  "564e8ef1c09f08d3e3244b652e61379ee5153a8ea014debce0490ac9f81ec8de",
}

// LaravelMinPHP is the oldest PHP the current Laravel (13) runs on.
const LaravelMinPHP = "8.3"

// laravelExtensions maps what Laravel needs to the Ubuntu package it's in
// (php<version>-<name>).
var laravelExtensions = []struct{ ext, pkg string }{
	{"ctype", "common"}, {"curl", "curl"}, {"dom", "xml"}, {"fileinfo", "common"}, {"mbstring", "mbstring"},
	{"openssl", "common"}, {"pdo_mysql", "mysql"}, {"session", "common"}, {"tokenizer", "common"}, {"xml", "xml"},
}

type LaravelCheckParams struct {
	PHPVersion string `json:"php_version"`
}

func (p LaravelCheckParams) Validate() error {
	return validate.PHPVersion(p.PHPVersion, []string{p.PHPVersion})
}

// LaravelCheck lists the PHP extensions Laravel misses and their packages.
type LaravelCheck struct {
	Missing  []string `json:"missing"`
	Packages []string `json:"packages"`
}

// laravelCheck reports whether a PHP version can run Laravel, so a site isn't
// created first and rolled back after.
func (d Deps) laravelCheck(ctx context.Context, _ agent.Actor, p LaravelCheckParams) (any, error) {
	if err := d.requireInstalledPHP(p.PHPVersion); err != nil {
		return nil, err
	}
	res, err := d.Runner.Run(ctx, phpBin(p.PHPVersion), "-m")
	if err != nil {
		return nil, fmt.Errorf("list PHP %s extensions: %s", p.PHPVersion, failure(res, err, 3))
	}
	have := strings.Fields(strings.ToLower(string(res.Stdout)))
	out := LaravelCheck{Missing: []string{}, Packages: []string{}}
	need := func(ext, pkg string) {
		out.Missing = append(out.Missing, ext)
		if name := "php" + p.PHPVersion + "-" + pkg; !slices.Contains(out.Packages, name) {
			out.Packages = append(out.Packages, name)
		}
	}
	for _, x := range laravelExtensions {
		if !slices.Contains(have, x.ext) {
			need(x.ext, x.pkg)
		}
	}
	// Composer unpacks its downloads with either of these.
	if unzip, _ := d.FS.Exists("/usr/bin/unzip"); !unzip && !slices.Contains(have, "zip") {
		need("zip", "zip")
	}
	return out, nil
}

type LaravelInstallParams struct {
	Domain     string `json:"domain"`
	Username   string `json:"username"`
	PHPVersion string `json:"php_version"`
	URL        string `json:"url"`
	DBName     string `json:"db_name"`
	DBUser     string `json:"db_user"`
	DBPassword string `json:"db_password"` // redacted in audit
}

func (p LaravelInstallParams) Validate() error {
	for _, err := range []error{
		(WPURLParams{Domain: p.Domain, Username: p.Username, PHPVersion: p.PHPVersion, URL: p.URL}).Validate(),
		validate.DBIdent(p.DBName),
		validate.DBIdent(p.DBUser),
		validate.Password(p.DBPassword),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

// laravelTmp is where Composer builds the project (it wants an empty folder)
// before it moves into the site's folder.
const laravelTmp = "tmp/laravel-new"

// laravelSite is a Laravel site's folder and user, for commands and file
// operations that all run as that user (never root).
type laravelSite struct {
	d    Deps
	site templates.Site
	cred system.Credential
}

func (d Deps) laravelSite(domain, username, php string) (laravelSite, error) {
	if err := d.requireInstalledPHP(php); err != nil {
		return laravelSite{}, err
	}
	if err := d.requireSiteUser(username); err != nil {
		return laravelSite{}, err
	}
	cred, err := d.Users.Lookup(username)
	if err != nil {
		return laravelSite{}, err
	}
	return laravelSite{d: d, site: templates.Site{Domain: domain, User: username, PHPVersion: php}, cred: cred}, nil
}

// php runs a PHP program in the site's folder.
func (l laravelSite) php(ctx context.Context, args ...string) error {
	tmp := l.site.Dir() + "/tmp"
	res, err := l.d.Runner.RunCmd(ctx, system.Cmd{
		Bin:  phpBin(l.site.PHPVersion),
		Args: args,
		Env: []string{"HOME=" + l.site.Home(), "TMPDIR=" + tmp, "COMPOSER_HOME=" + tmp + "/composer",
			"COMPOSER_CACHE_DIR=" + tmp + "/composer/cache", "COMPOSER_NO_INTERACTION=1"},
		Dir: l.site.Dir(),
		As:  &l.cred,
	})
	if err != nil {
		return fmt.Errorf("%s", failure(res, err, 8))
	}
	return nil
}

func (l laravelSite) file(ctx context.Context, req fileops.Request) (fileops.Response, error) {
	req.Root = l.site.Dir()
	resp, err := l.d.FileOps.Run(ctx, l.cred, req)
	if err == nil && resp.Error != "" {
		err = agent.Errorf("fs_error", "%s %s: %s", req.Op, req.Path, resp.Error)
	}
	return resp, err
}

// editEnv changes settings in the project's .env.
func (l laravelSite) editEnv(ctx context.Context, from string, set [][2]string) error {
	resp, err := l.file(ctx, fileops.Request{Op: "read", Path: from})
	if err != nil {
		return err
	}
	if resp.Size > int64(len(resp.Data)) {
		return fmt.Errorf("%s is too large", from)
	}
	_, err = l.file(ctx, fileops.Request{Op: "write", Path: ".env", Chunk: []byte(setEnv(string(resp.Data), set)), Final: true, Private: from != ".env"})
	return err
}

// setEnv sets KEY=value lines in a .env file. A commented-out line
// ("# DB_HOST=…", as Laravel ships them) is replaced too; missing keys are
// added at the end. Values must not need quoting.
func setEnv(env string, set [][2]string) string {
	for _, kv := range set {
		line := kv[0] + "=" + kv[1]
		re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(kv[0]) + `=[^\r\n]*`)
		if !re.MatchString(env) {
			re = regexp.MustCompile(`(?m)^#[ \t]*` + regexp.QuoteMeta(kv[0]) + `=[^\r\n]*`)
		}
		if loc := re.FindStringIndex(env); loc != nil {
			env = env[:loc[0]] + line + env[loc[1]:]
			continue
		}
		env = strings.TrimRight(env, "\n") + "\n" + line + "\n"
	}
	return env
}

// laravelInstall creates a new Laravel project with Composer in the site's
// folder: Laravel's public/ is the folder nginx serves, and .env stays
// outside it. Everything runs as the site's user, and the database password
// only ever goes into .env.
func (d Deps) laravelInstall(ctx context.Context, _ agent.Actor, p LaravelInstallParams) (any, error) {
	l, err := d.laravelSite(p.Domain, p.Username, p.PHPVersion)
	if err != nil {
		return nil, err
	}
	phar, err := d.Composer.Ensure(ctx)
	if err != nil {
		return nil, err
	}
	// --no-scripts: the project's own set-up would create an SQLite database;
	// its steps follow below, with MySQL.
	if err := l.php(ctx, phar, "create-project", "laravel/laravel", l.site.Dir()+"/"+laravelTmp,
		"--prefer-dist", "--no-dev", "--no-scripts", "--no-progress", "--no-interaction", "--no-ansi"); err != nil {
		return nil, fmt.Errorf("composer create-project: %w", err)
	}

	// Into place. public/ only holds Layte's placeholder page at this point.
	if _, err := l.file(ctx, fileops.Request{Op: "delete", Path: "public"}); err != nil {
		return nil, err
	}
	made, err := l.file(ctx, fileops.Request{Op: "list", Path: laravelTmp})
	if err != nil {
		return nil, err
	}
	for _, e := range made.Entries {
		if _, err := l.file(ctx, fileops.Request{Op: "rename", Path: laravelTmp + "/" + e.Name, To: e.Name}); err != nil {
			return nil, err
		}
	}
	for _, dir := range []string{laravelTmp, "tmp/composer"} {
		l.file(ctx, fileops.Request{Op: "delete", Path: dir}) // clean-up; the cache may not exist
	}

	key := make([]byte, 32)
	rand.Read(key) // never fails (Go 1.24+)
	if err := l.editEnv(ctx, ".env.example", [][2]string{
		{"APP_NAME", `"` + p.Domain + `"`},
		{"APP_ENV", "production"},
		{"APP_KEY", "base64:" + base64.StdEncoding.EncodeToString(key)},
		{"APP_DEBUG", "false"},
		{"APP_URL", p.URL},
		{"LOG_LEVEL", "warning"},
		{"DB_CONNECTION", "mysql"},
		{"DB_HOST", "localhost"},
		{"DB_PORT", "3306"},
		{"DB_DATABASE", p.DBName},
		{"DB_USERNAME", p.DBUser},
		{"DB_PASSWORD", p.DBPassword},
		// No queue worker runs, so queued jobs run right away instead of never.
		{"QUEUE_CONNECTION", "sync"},
	}); err != nil {
		return nil, fmt.Errorf("write .env: %w", err)
	}
	for _, cmd := range [][]string{
		{"package:discover"},
		{"migrate", "--force"}, // --force: APP_ENV is production
		{"storage:link"},
	} {
		if err := l.php(ctx, append([]string{"artisan", "--no-ansi", "--no-interaction"}, cmd...)...); err != nil {
			return nil, fmt.Errorf("artisan %s: %w", cmd[0], err)
		}
	}
	return map[string]string{"path": l.site.Dir(), "composer": composerVersion}, nil
}

// LaravelURLParams are WordPress's: the same site, PHP version and address.
type LaravelURLParams WPURLParams

func (p LaravelURLParams) Validate() error { return WPURLParams(p).Validate() }

// laravelSetURL updates APP_URL in .env (links in emails and commands use
// it), and Laravel's copy of it if the configuration is cached.
func (d Deps) laravelSetURL(ctx context.Context, _ agent.Actor, p LaravelURLParams) (any, error) {
	l, err := d.laravelSite(p.Domain, p.Username, p.PHPVersion)
	if err != nil {
		return nil, err
	}
	if err := l.editEnv(ctx, ".env", [][2]string{{"APP_URL", p.URL}}); err != nil {
		return nil, err
	}
	if _, err := l.file(ctx, fileops.Request{Op: "stat", Path: "bootstrap/cache/config.php"}); err == nil {
		if err := l.php(ctx, "artisan", "--no-ansi", "--no-interaction", "config:cache"); err != nil {
			return nil, fmt.Errorf("artisan config:cache: %w", err)
		}
	}
	return map[string]string{"url": p.URL}, nil
}

// LaravelScheduleCommand is the cron command that runs Laravel's scheduled
// tasks (every minute; cron starts it in the site's folder).
func LaravelScheduleCommand(phpVersion string) string {
	return phpBin(phpVersion) + " artisan schedule:run --quiet"
}

// fakeComposer mirrors what create-project leaves behind, for dev mode.
func fakeComposer(root system.FS, c system.Cmd) (system.Result, error) {
	if len(c.Args) < 4 || c.Args[1] != "create-project" {
		return system.Result{}, nil
	}
	dir := c.Args[3]
	for name, body := range map[string]string{
		"artisan":               "#!/usr/bin/env php\n<?php // fake Laravel (dev mode)\n",
		"composer.json":         "{\n    \"name\": \"laravel/laravel\"\n}\n",
		".env.example":          "APP_NAME=Laravel\nAPP_ENV=local\nAPP_KEY=\nAPP_DEBUG=true\nAPP_URL=http://localhost\n\nDB_CONNECTION=sqlite\n# DB_HOST=127.0.0.1\n# DB_PORT=3306\n# DB_DATABASE=laravel\n# DB_USERNAME=root\n# DB_PASSWORD=\n\nQUEUE_CONNECTION=database\n",
		"public/index.php":      "<?php // fake Laravel (dev mode)\n",
		"routes/web.php":        "<?php\n",
		"storage/logs/.gitkeep": "",
	} {
		if i := strings.LastIndexByte(name, '/'); i > 0 {
			root.MkdirAll(dir+"/"+name[:i], 0o755)
		} else {
			root.MkdirAll(dir, 0o755)
		}
		if err := root.WriteFileAtomic(dir+"/"+name, []byte(body), 0o644); err != nil {
			return system.Result{}, err
		}
	}
	time.Sleep(300 * time.Millisecond) // feel a little like real work in the UI
	return system.Result{Stdout: []byte("Created project in " + dir + "\n")}, nil
}

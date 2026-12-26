package actions

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
)

const laravelRelease = "releases/20261226113000"

// laravelTest is a fake Laravel site with a version ready to go live.
type laravelTest struct {
	d      Deps
	p      LaravelDeployParams
	failOn string // a part of the command that fails
	status []int  // the home page's answers; the last one repeats
	calls  []string
	tables string // of the site's database
	users  string // "1" if there are users
}

func init() { opcacheWait = 0 }

func newLaravelTest(t *testing.T) *laravelTest {
	t.Helper()
	d := devDeps(t)
	s := &laravelTest{d: d, status: []int{200}, users: "0"}
	s.p = LaravelDeployParams{AppRef: newAppSite(t, d).AppRef, PHPVersion: "8.3", Op: "publish", Dir: laravelRelease}
	fr := d.Runner.(*system.FakeRunner)
	orig := fr.Handle
	fr.Handle = func(c system.Cmd) (system.Result, error) {
		if c.Bin == mysqlBin {
			sql := string(c.Stdin)
			switch {
			case strings.Contains(sql, "information_schema.tables"):
				return system.Result{Stdout: []byte(s.tables)}, nil
			case strings.Contains(sql, "EXISTS("):
				return system.Result{Stdout: []byte(s.users + "\n")}, nil
			}
			s.calls = append(s.calls, strings.TrimSpace(sql))
			return system.Result{}, nil
		}
		if c.Bin == systemdRunBin {
			i := slices.Index(c.Args, "app-run")
			cmd := strings.Join(c.Args[i+2:], " ")
			s.calls = append(s.calls, strings.TrimPrefix(cmd, "/usr/bin/php8.3 artisan --no-ansi --no-interaction "))
			if s.failOn != "" && strings.Contains(cmd, s.failOn) {
				return system.Result{}, &system.ExitError{Bin: c.Bin, ExitCode: 1}
			}
			return system.Result{}, nil
		}
		return orig(c)
	}
	s.d.SiteCheck = func(context.Context, string, bool) (int, error) {
		n := s.status[0]
		if len(s.status) > 1 {
			s.status = s.status[1:]
		}
		return n, nil
	}
	deployFiles(t, d, ".", map[string]string{
		".env": "APP_NAME=x\nDB_PASSWORD=\"hunter2hunter2\"\n", "artisan": "old", "composer.json": "{}", "public/index.php": "old", "routes/web.php": "old",
		"database/database.sqlite": "data", "storage/app/upload.jpg": "mine", "mine.txt": "mine",
	})
	s.release(t, laravelRelease, "new")
	return s
}

func (s *laravelTest) release(t *testing.T, dir, body string) {
	t.Helper()
	deployFiles(t, s.d, dir, map[string]string{
		"artisan": body, "composer.json": "{}", "public/index.php": body, "routes/web.php": body, "lang/en.php": body, "database/seeders/x.php": body,
		"storage/app/upload.jpg": "repository", "bootstrap/cache/config.php": "stale", ".git/HEAD": "x",
	})
}

func (s *laravelTest) read(name string) string {
	b, _ := s.d.FS.ReadFile("/home/apptest/app.test/" + name)
	return string(b)
}

func (s *laravelTest) deploy(t *testing.T) AppResult {
	t.Helper()
	s.calls = nil
	out, err := s.d.laravelDeploy(ctx, agent.Actor{}, s.p)
	if err != nil {
		t.Fatal(err)
	}
	return out.(AppResult)
}

func (s *laravelTest) want(t *testing.T, files map[string]string) {
	t.Helper()
	for name, want := range files {
		if got := s.read(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestLaravelBuild(t *testing.T) {
	s := newLaravelTest(t)
	p := LaravelBuildParams{AppRef: s.p.AppRef, PHPVersion: "8.3", Node: "24", Dir: laravelRelease}
	build := func() AppResult {
		t.Helper()
		s.calls = nil
		out, err := s.d.laravelBuild(ctx, agent.Actor{}, p)
		if err != nil {
			t.Fatal(err)
		}
		return out.(AppResult)
	}
	if res := build(); !res.OK || len(s.calls) != 1 || !strings.Contains(s.calls[0], "composer-"+composerVersion+".phar install --no-dev --prefer-dist") {
		t.Fatalf("%+v %q", res, s.calls)
	}
	s.want(t, map[string]string{laravelRelease + "/.env": s.read(".env"), laravelRelease + "/.git/HEAD": ""})

	// Assets are built with the site's own PHP in reach, unless they are in the repository.
	deployFiles(t, s.d, laravelRelease, map[string]string{"package.json": `{"scripts":{"build":"vite build"}}`, "node_modules/x/y.js": "x"})
	if res := build(); !res.OK || !strings.HasSuffix(s.calls[len(s.calls)-1], "npm-cli.js run build") {
		t.Fatalf("%+v %q", res, s.calls)
	}
	last := s.d.Runner.(*system.FakeRunner).CallList()
	if call := last[len(last)-1]; !strings.Contains(call, "--setenv=PATH=/usr/local/lib/layte/php/8.3:") {
		t.Errorf("php isn't the site's: %s", call)
	}
	if s.read(laravelRelease+"/node_modules/x/y.js") != "" {
		t.Error("node_modules stays")
	}
	deployFiles(t, s.d, laravelRelease, map[string]string{laravelAssets: "{}"})
	if res := build(); !res.OK || len(s.calls) != 1 {
		t.Errorf("built although the assets are there: %+v %q", res, s.calls)
	}

	s.failOn = "install"
	deployFiles(t, s.d, "logs", map[string]string{"deploy.log": "password is hunter2hunter2\n"})
	if res := build(); res.OK || !strings.Contains(res.Reason, "Composer") || strings.Join(res.Output, "") != "password is ***" {
		t.Errorf("%+v", res)
	}
	for _, missing := range []string{laravelRelease + "/artisan", ".env"} {
		s.d.FS.Remove("/home/apptest/app.test/" + missing)
		if res := build(); res.OK || !strings.Contains(res.Reason, "there is no "+missing[strings.LastIndex(missing, "/")+1:]) {
			t.Errorf("without %s: %+v", missing, res)
		}
		deployFiles(t, s.d, laravelRelease, map[string]string{"artisan": "x"})
	}
}

func TestLaravelDeploy(t *testing.T) {
	s := newLaravelTest(t)
	res := s.deploy(t)
	if !res.OK || len(res.Notes) != 0 {
		t.Fatalf("%+v", res)
	}
	if got, want := strings.Join(s.calls, "|"), "down --retry=15|storage:link --force|view:clear|migrate --force|up"; got != want {
		t.Errorf("ran %s, want %s", got, want)
	}
	s.want(t, map[string]string{
		"public/index.php": "new", "lang/en.php": "new", "mine.txt": "mine", "storage/app/upload.jpg": "mine", "database/database.sqlite": "data",
		"bootstrap/cache/config.php": "", "releases/previous/public/index.php": "old", "releases/previous/database/database.sqlite": "", "releases/replaced/artisan": "",
	})
	if !strings.Contains(s.read(".env"), "hunter2") {
		t.Error(".env changed")
	}

	// Back, with the settings cached as they were, and forth.
	deployFiles(t, s.d, ".", map[string]string{"bootstrap/cache/config.php": "cached"})
	s.p.Op, s.p.Dir = "rollback", ""
	if res := s.deploy(t); !res.OK || strings.Join(s.calls, "|") != "down --retry=15|storage:link --force|view:clear|optimize|up" {
		t.Errorf("roll back: %+v %q", res, s.calls)
	}
	s.want(t, map[string]string{"public/index.php": "old", "database/database.sqlite": "data", "releases/previous/public/index.php": "new"})
	if s.deploy(t); s.read("public/index.php") != "new" {
		t.Error("rolling back twice doesn't return to the newer version")
	}
}

func TestLaravelDeployGoesBack(t *testing.T) {
	for name, tt := range map[string]struct {
		failOn string
		status []int
		reason string
	}{
		"it doesn't start":   {failOn: "view:clear", reason: "the project doesn't start"},
		"a broken migration": {failOn: "migrate", reason: "the migrations failed"},
		"a broken home page": {status: []int{200, 500}, reason: "HTTP 500"},
		"no answer":          {status: []int{302, 0}, reason: "doesn't answer"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newLaravelTest(t)
			s.failOn = tt.failOn
			if tt.status != nil {
				s.status = tt.status
			}
			res := s.deploy(t)
			if res.OK || !strings.Contains(res.Reason, tt.reason) || !strings.Contains(res.Reason, "previous version is live again") {
				t.Errorf("%+v", res)
			}
			if s.calls[len(s.calls)-1] != "up" {
				t.Errorf("stays in maintenance mode: %q", s.calls)
			}
			s.want(t, map[string]string{"public/index.php": "old", "routes/web.php": "old", "lang/en.php": "", "database/database.sqlite": "data", "storage/app/upload.jpg": "mine"})
		})
	}
	t.Run("it was broken before", func(t *testing.T) {
		s := newLaravelTest(t)
		s.status = []int{500}
		if res := s.deploy(t); !res.OK || len(res.Notes) != 1 || s.read("artisan") != "new" {
			t.Errorf("%+v", res)
		}
	})
	t.Run("the user's maintenance mode stays", func(t *testing.T) {
		s := newLaravelTest(t)
		s.status = []int{503}
		deployFiles(t, s.d, "storage/framework", map[string]string{"down": "{}"})
		if res := s.deploy(t); !res.OK || !strings.Contains(strings.Join(res.Notes, ""), "still is") || slices.Contains(s.calls, "up") {
			t.Errorf("%+v %q", res, s.calls)
		}
	})
}

// The first deploy replaces the tables of the project Layte created, but only
// if nothing was ever done with them.
func TestLaravelStarterTables(t *testing.T) {
	const starter = "cache\ncache_locks\nfailed_jobs\njob_batches\njobs\nmigrations\npassword_reset_tokens\nsessions\nusers\n"
	for name, tt := range map[string]struct {
		tables, users string
		dropped       bool
	}{
		"unused":          {starter, "0", true},
		"has users":       {starter, "1", false},
		"has more tables": {starter + "orders\n", "0", false},
		"empty":           {"", "0", false},
		"another app's":   {"users\n", "0", false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newLaravelTest(t)
			s.tables, s.users, s.p.StarterDB = tt.tables, tt.users, "apptest"
			if res := s.deploy(t); !res.OK {
				t.Fatalf("%+v", res)
			}
			if got := strings.Contains(strings.Join(s.calls, "|"), "DROP TABLE IF EXISTS `apptest`.`cache`"); got != tt.dropped {
				t.Errorf("dropped = %v: %q", got, s.calls)
			}
		})
	}
	s := newLaravelTest(t)
	s.tables, s.p.StarterDB, s.status = starter, "apptest", []int{200, 500}
	s.deploy(t)
	if got := strings.Join(s.calls, "|"); strings.Count(got, "DROP TABLE") != 2 || !strings.HasSuffix(got, "|migrate --force|view:clear|up") {
		t.Errorf("the old project doesn't get its tables back: %s", got)
	}
}

func TestLaravelDeployValidate(t *testing.T) {
	ok := LaravelDeployParams{AppRef: AppRef{"app.test", "apptest"}, PHPVersion: "8.3", Op: "publish", Dir: laravelRelease}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*LaravelDeployParams){
		"operation": func(p *LaravelDeployParams) { p.Op = "x" },
		"folder":    func(p *LaravelDeployParams) { p.Dir = "releases/../x" },
		"no folder": func(p *LaravelDeployParams) { p.Dir = "" },
		"database":  func(p *LaravelDeployParams) { p.StarterDB = "a`; DROP" },
		"PHP":       func(p *LaravelDeployParams) { p.PHPVersion = "8.3/../x" },
		"domain":    func(p *LaravelDeployParams) { p.Domain = "../x" },
	} {
		p := ok
		change(&p)
		if p.Validate() == nil {
			t.Errorf("bad %s accepted", name)
		}
	}
}

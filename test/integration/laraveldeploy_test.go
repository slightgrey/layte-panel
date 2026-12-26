//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/sites"
)

// A real Laravel project from a private repository: first deploy over the
// project Layte created, versions that fail, roll back.
func TestDeployLaravel(t *testing.T) {
	const domain = "ldeploy-it.test"
	e := setup(t)
	ctx := context.Background()
	g := newGitServer(t)
	versions := phpVersions(t)
	php := versions[len(versions)-1]
	site := newSite(t, e, sites.CreateRequest{Domain: domain, Kind: "laravel", PHPVersion: php}, "/etc/layte/deploy/"+domain, "/etc/layte/deploy/"+domain+".pub")
	dir := "/home/" + site.SystemUser + "/" + domain
	work := g.dir + "/work"
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, out)
		}
		return string(out)
	}
	commit := func(files map[string]string, remove ...string) {
		t.Helper()
		for name, body := range files {
			run("runuser", "-u", "git", "--", "mkdir", "-p", filepath.Dir(work+"/"+name))
			writeAs(t, "git", work+"/"+name, body)
		}
		for _, name := range remove {
			os.RemoveAll(work + "/" + name)
		}
		g.git(t, work, "add", "-A")
		g.git(t, work, "commit", "-q", "-m", "it")
		g.git(t, work, "push", "-q", g.dir+"/app.git", "main")
	}
	deploy := func() string {
		t.Helper()
		job, err := e.svc.Deploy(ctx, e.actor, site)
		e.job(t, job, err)
		site = mustSite(t, e, site.ID)
		rec, err := e.st.JobByID(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		return rec.EventsJSON
	}
	deployFails := func(want ...string) {
		t.Helper()
		job, err := e.svc.Deploy(ctx, e.actor, site)
		msg := e.failed(t, job, err)
		for _, w := range want {
			if !strings.Contains(msg, w) {
				t.Errorf("no %q in: %s", w, msg)
			}
		}
	}

	// The repository: Laravel's own project, whose first migration has the
	// name (and content) of an older Laravel.
	for _, name := range []string{"app", "artisan", "bootstrap", "composer.json", "composer.lock", "config", "database", "package.json", "public", "resources", "routes", "storage", "vite.config.js", ".gitignore"} {
		run("cp", "-r", dir+"/"+name, work+"/"+name)
	}
	run("rm", "-rf", work+"/public/storage", work+"/storage/logs/laravel.log")
	run("chown", "-R", "git:git", work)
	users, _ := filepath.Glob(work + "/database/migrations/*create_users_table.php")
	if len(users) != 1 {
		t.Fatalf("migrations: %v", users)
	}
	run("mv", users[0], work+"/database/migrations/2014_10_12_000000_create_users_table.php")
	route := func(text string) string {
		return `<?php
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Route;
Route::get('/', fn () => view('it'));
Route::get('/info', fn () => ` + text + ` . ' ' . DB::table('notes')->count() . ' ' . config('app.it') . ' ' . base_path() . ' ' . exec('id -un'));
`
	}
	migration := func(up string) string {
		return `<?php
use Illuminate\Database\Migrations\Migration;
use Illuminate\Database\Schema\Blueprint;
use Illuminate\Support\Facades\Schema;
return new class extends Migration { public function up(): void { ` + up + ` } };
`
	}
	composerJSON, _ := os.ReadFile(work + "/composer.json")
	writeAs(t, "git", work+"/.env", "APP_KEY=from-the-repository\n")
	g.git(t, work, "add", "-f", ".env")
	commit(map[string]string{
		"routes/web.php":               route("'one'"),
		"resources/views/it.blade.php": `<title>view-one</title> @vite(['resources/css/app.css', 'resources/js/app.js'])`,
		"database/migrations/2026_01_01_000000_create_notes_table.php": migration(`Schema::create('notes', fn (Blueprint $t) => $t->id());`),
	})

	if err := e.svc.SetSource(ctx, site, sites.SourceFields{Repo: itRepo}); err != nil {
		t.Fatal(err)
	}
	site = mustSite(t, e, site.ID)
	key, err := e.svc.DeployKey(ctx, e.actor, site)
	if err != nil {
		t.Fatal(err)
	}
	writeAs(t, "git", g.dir+"/.ssh/authorized_keys", key+"\n")
	run("chmod", "600", g.dir+"/.ssh/authorized_keys")

	dotenv, _ := os.ReadFile(dir + "/.env")
	run("runuser", "-u", site.SystemUser, "--", "mkdir", "-p", dir+"/storage/app/public")
	writeAs(t, site.SystemUser, dir+"/storage/app/public/upload.txt", "an-upload")
	writeAs(t, site.SystemUser, dir+"/mine.txt", "mine")

	log := deploy()
	if !strings.Contains(log, "empty tables") {
		t.Errorf("job: %s", log)
	}
	home := eventually(t, domain, "/", "view-one")
	_, rest, _ := strings.Cut(home, `/build/assets/`)
	asset, _, _ := strings.Cut(rest, `"`)
	if st := status(t, domain, "/build/assets/"+asset); asset == "" || st != "200" {
		t.Errorf("asset %q: %s", asset, st)
	}
	if info := getPath(t, domain, "/info"); !strings.Contains(info, "one 0  "+dir+" "+site.SystemUser) {
		t.Errorf("info: %.600s", info)
	}
	if up := getPath(t, domain, "/storage/upload.txt"); !strings.Contains(up, "an-upload") {
		t.Errorf("uploads: %.300s", up)
	}
	if now, _ := os.ReadFile(dir + "/.env"); string(now) != string(dotenv) {
		t.Errorf(".env changed:\n%s", now)
	}
	if _, err := os.Stat(dir + "/mine.txt"); err != nil {
		t.Error(err)
	}
	for _, gone := range []string{dir + "/.git", dir + "/node_modules", dir + "/tmp/composer", dir + "/tmp/npm", dir + "/storage/framework/down", dir + "/releases/replaced", dir + "/vendor/phpunit"} {
		if _, err := os.Lstat(gone); err == nil {
			t.Errorf("%s is there", gone)
		}
	}
	if left, _ := filepath.Glob(dir + "/releases/*"); len(left) != 1 {
		t.Errorf("releases: %v", left)
	}
	if out := run("find", dir, "-user", "root"); out != "" {
		t.Errorf("owned by root:\n%s", out)
	}
	if st := status(t, domain, "/.env"); st != "403" {
		t.Errorf(".env: %s", st)
	}

	artisan := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("/usr/sbin/runuser", append([]string{"-u", site.SystemUser, "--", "/usr/bin/php" + php, "artisan"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("artisan %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	artisan("optimize") // the user caches the settings: deploys keep that up

	// Versions that can't go live. The assets come from the repository now.
	commit(map[string]string{"public/build/manifest.json": `{"resources/css/app.css":{"file":"a.css","src":"resources/css/app.css","isEntry":true},"resources/js/app.js":{"file":"a.js","src":"resources/js/app.js","isEntry":true}}`,
		"database/migrations/2026_01_02_000000_bad.php": migration(`Schema::table('no_such_table', fn (Blueprint $t) => $t->string('x'));`), "routes/web.php": route("'never'")})
	g.git(t, work, "add", "-f", "public/build/manifest.json")
	g.git(t, work, "commit", "-q", "-m", "assets")
	g.git(t, work, "push", "-q", g.dir+"/app.git", "main")
	deployFails("the migrations failed", "no_such_table", "previous version is live again")
	if info := getPath(t, domain, "/info"); !strings.Contains(info, "one 0") {
		t.Errorf("after a bad migration: %.600s", info)
	}
	commit(map[string]string{"routes/web.php": `<?php Illuminate\Support\Facades\Route::get('/', function () { throw new Exception('it-broke'); });`}, "database/migrations/2026_01_02_000000_bad.php")
	deployFails("HTTP 500", "previous version is live again")
	eventually(t, domain, "/", "view-one")
	commit(map[string]string{"composer.json": `{"require":{"layte-it/none":"1.0"}}`})
	deployFails("Composer couldn't install")
	eventually(t, domain, "/", "view-one")

	// The next good one, back, and forth.
	commit(map[string]string{"composer.json": string(composerJSON), "routes/web.php": route("'two'"), "resources/views/it.blade.php": `<title>view-two</title> @vite(['resources/css/app.css', 'resources/js/app.js'])`,
		"database/migrations/2026_01_03_000000_note.php": migration(`Illuminate\Support\Facades\DB::table('notes')->insert(['id' => 7]);`)})
	deploy()
	eventually(t, domain, "/", "view-two")
	if _, err := os.Stat(dir + "/bootstrap/cache/config.php"); err != nil {
		t.Errorf("the settings aren't cached any more: %v", err)
	}
	for _, want := range []string{"one", "two"} {
		job, err := e.svc.RollBack(ctx, e.actor, site)
		e.job(t, job, err)
		eventually(t, domain, "/", "view-"+want)
		if info := getPath(t, domain, "/info"); !strings.Contains(info, want+" 1  "+dir) {
			t.Errorf("after rolling back to %s: %.600s", want, info)
		}
		site = mustSite(t, e, site.ID)
	}
	if out := artisan("schedule:run", "--quiet"); out != "" {
		t.Errorf("scheduler: %s", out)
	}
	nginxTestOK(t)
}

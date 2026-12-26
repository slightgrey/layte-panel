//go:build integration

package integration

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/sites"
)

// A user for a real Filament panel: refused while nobody could sign in,
// then created, and checked with the project's own login.
func TestLaravelAdminUser(t *testing.T) {
	const domain = "ladmin-it.test"
	e := setup(t)
	ctx := context.Background()
	versions := phpVersions(t)
	php := versions[len(versions)-1]
	bin := "/usr/bin/php" + php
	if mods, _ := exec.Command(bin, "-m").Output(); !strings.Contains(string(mods), "\nintl\n") {
		t.Skipf("PHP %s has no intl extension, which Filament needs", php)
	}
	site := newSite(t, e, sites.CreateRequest{Domain: domain, Kind: "laravel", PHPVersion: php})
	dir := "/home/" + site.SystemUser + "/" + domain
	asUser := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("runuser", append([]string{"-u", site.SystemUser, "--", "env", "HOME=" + dir + "/tmp", bin}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	refused := func(want string) {
		t.Helper()
		if _, err := e.svc.CreateLaravelAdmin(ctx, e.actor, site, "Ann", "ann@example.com"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}

	refused("doesn't have Filament")
	phars, _ := os.ReadDir("/usr/local/lib/layte")
	composer := ""
	for _, f := range phars {
		if strings.HasPrefix(f.Name(), "composer-") {
			composer = "/usr/local/lib/layte/" + f.Name()
		}
	}
	asUser("-d", "memory_limit=-1", composer, "require", "filament/filament:~5.0", "--update-no-dev", "--no-interaction", "--no-progress")
	refused("no panel yet")
	asUser("artisan", "filament:install", "--panels", "--no-interaction")
	refused("app/Models/User.php says who may")

	model, err := os.ReadFile(dir + "/app/Models/User.php")
	if err != nil {
		t.Fatal(err)
	}
	const class = "class User extends Authenticatable\n{"
	if !strings.Contains(string(model), class) {
		t.Fatalf("User.php:\n%s", model)
	}
	writeAs(t, site.SystemUser, dir+"/app/Models/User.php", strings.Replace(string(model), class,
		`class User extends Authenticatable implements \Filament\Models\Contracts\FilamentUser
{
    public function canAccessPanel(\Filament\Panel $panel): bool
    {
        return str_ends_with($this->email, '@example.com') && $this->hasVerifiedEmail();
    }
`, 1))

	user, err := e.svc.CreateLaravelAdmin(ctx, e.actor, site, "Ann O'Neil", "ann@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !user.Allowed || user.URL != "http://"+domain+"/admin/login" || user.ModelFile != "app/Models/User.php" {
		t.Errorf("user: allowed %v, %s, %s", user.Allowed, user.URL, user.ModelFile)
	}
	if st := status(t, domain, "/admin/login"); st != "200" {
		t.Errorf("sign-in page: %s", st)
	}
	login := func(pw string) string {
		return asUser("artisan", "tinker", "--execute", `echo Auth::validate(['email' => 'ann@example.com', 'password' => '`+pw+`']) ? 'signed-in' : 'refused';`)
	}
	if out := login(user.Password); !strings.Contains(out, "signed-in") {
		t.Errorf("right password: %s", out)
	}
	if out := login("wrong"); !strings.Contains(out, "refused") {
		t.Errorf("wrong password: %s", out)
	}
	refused("already exists")
	if other, err := e.svc.CreateLaravelAdmin(ctx, e.actor, site, "Bob", "bob@other.test"); err != nil || other.Allowed {
		t.Errorf("a user the project doesn't let in: %+v, %v", other.Allowed, err)
	}
	if out, _ := exec.Command("find", dir, "-user", "root").Output(); len(out) != 0 {
		t.Errorf("owned by root:\n%s", out)
	}
}

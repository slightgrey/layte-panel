package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// Laravel has no admin page of its own. Filament is the usual free one, and
// Layte can create its users: what `artisan make:filament-user` does, but
// that command takes the password as an argument, where every user of the
// server can read it in the process list.

// filamentDir is there if the project has Filament's admin panel.
const filamentDir = "vendor/filament/filament"

// adminMark starts the line with the answer: the project may print its own.
const adminMark = "layte-admin:"

// filamentUserPHP creates a user in the project's default panel (Filament 3
// and newer). It reads {name, email, password} from stdin and prints an
// AdminUser as JSON.
const filamentUserPHP = `
$in = json_decode(stream_get_contents(STDIN), true);
$say = function (array $out) { fwrite(STDOUT, "\n` + adminMark + `" . json_encode($out, JSON_INVALID_UTF8_SUBSTITUTE) . "\n"); exit(0); };
try {
    require getcwd() . '/vendor/autoload.php';
    $app = require getcwd() . '/bootstrap/app.php';
    $app->make(Illuminate\Contracts\Console\Kernel::class)->bootstrap();
    $panel = null;
    foreach (Filament\Facades\Filament::getPanels() as $p) {
        if ($panel === null || $p->isDefault()) { $panel = $p; }
    }
    if ($panel === null) { $say(['problem' => 'no_panel']); }
    $model = $panel->auth()->getProvider()->getModel();
    $file = str_replace(getcwd() . '/', '', (string) (new ReflectionClass($model))->getFileName());
    // Filament's own rule: outside APP_ENV=local, nobody gets in without it.
    $rule = is_subclass_of($model, Filament\Models\Contracts\FilamentUser::class);
    if (! $rule && config('app.env') !== 'local') { $say(['problem' => 'no_access_rule', 'model_file' => $file]); }
    if ($model::query()->where('email', $in['email'])->exists()) { $say(['problem' => 'exists']); }
    $user = new $model;
    $user->forceFill(['name' => $in['name'], 'email' => $in['email'], 'password' => Illuminate\Support\Facades\Hash::make($in['password'])])->save();
    $user = $user->fresh();
    // Whoever runs the site vouches for the address; many access rules ask for it.
    if (array_key_exists('email_verified_at', $user->getAttributes())) { $user->forceFill(['email_verified_at' => now()])->save(); }
    try { $allowed = ! $rule || (bool) $user->canAccessPanel($panel); } catch (Throwable $e) { $allowed = false; }
    try { $url = $panel->getLoginUrl() ?? $panel->getUrl(); } catch (Throwable $e) { $url = null; }
    $say(['allowed' => $allowed, 'url' => $url, 'model_file' => $file]);
} catch (Throwable $e) {
    // A database error's own message repeats the values, with the password's hash.
    $e = $e instanceof Illuminate\Database\QueryException ? ($e->getPrevious() ?? $e) : $e;
    $say(['problem' => 'failed', 'message' => substr($e->getMessage(), 0, 500)]);
}
`

// LaravelRef names a Laravel site.
type LaravelRef struct {
	AppRef
	PHPVersion string `json:"php_version"`
}

func (p LaravelRef) Validate() error {
	return errors.Join(p.AppRef.Validate(), validate.PHPVersion(p.PHPVersion, []string{p.PHPVersion}))
}

// LaravelAdmin says whether the project has an admin panel Layte knows.
type LaravelAdmin struct {
	Filament bool `json:"filament"`
}

func (d Deps) laravelAdmin(ctx context.Context, _ agent.Actor, p LaravelRef) (any, error) {
	l, err := d.laravelSite(p.Domain, p.Username, p.PHPVersion)
	if err != nil {
		return nil, err
	}
	return LaravelAdmin{Filament: d.siteFileType(ctx, l.site, filamentDir) == "dir"}, nil
}

type LaravelAdminUserParams struct {
	LaravelRef
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"` // redacted in audit
}

func (p LaravelAdminUserParams) Validate() error {
	return errors.Join(p.LaravelRef.Validate(), validate.Title(p.Name), validate.Email(p.Email), validate.Password(p.Password))
}

// AdminUser is the created user, or the Problem that kept it from being made.
type AdminUser struct {
	Problem   string `json:"problem,omitempty"` // no_filament, no_panel, no_access_rule, exists or failed
	Message   string `json:"message,omitempty"` // for failed
	Allowed   bool   `json:"allowed"`           // the project lets this user into the panel
	URL       string `json:"url,omitempty"`     // where to sign in
	ModelFile string `json:"model_file,omitempty"`
}

func (d Deps) laravelAdminUser(ctx context.Context, _ agent.Actor, p LaravelAdminUserParams) (any, error) {
	l, err := d.laravelSite(p.Domain, p.Username, p.PHPVersion)
	if err != nil {
		return nil, err
	}
	if d.siteFileType(ctx, l.site, filamentDir) != "dir" {
		return AdminUser{Problem: "no_filament"}, nil
	}
	in, err := json.Marshal(map[string]string{"name": p.Name, "email": p.Email, "password": p.Password})
	if err != nil {
		return nil, err
	}
	// The code after -r is always the same; what the user typed goes to stdin.
	res, err := d.Runner.RunCmd(ctx, system.Cmd{
		Bin:   phpBin(p.PHPVersion),
		Args:  []string{"-d", "display_errors=stderr", "-r", filamentUserPHP},
		Stdin: in,
		Env:   []string{"HOME=" + l.site.Home(), "TMPDIR=" + l.site.Dir() + "/tmp"},
		Dir:   l.site.Dir(),
		As:    &l.cred,
	})
	hide := func(s string) string {
		return strings.Join(l.mask(ctx, []string{strings.ReplaceAll(s, p.Password, "***")}), "")
	}
	if err != nil {
		return AdminUser{Problem: "failed", Message: hide(failure(res, err, 3))}, nil
	}
	i := bytes.LastIndex(res.Stdout, []byte("\n"+adminMark))
	if i < 0 {
		return nil, fmt.Errorf("the project stopped before the user was created: %s", hide(lastLines(res.Output(), 3)))
	}
	answer, _, _ := bytes.Cut(res.Stdout[i+1+len(adminMark):], []byte("\n"))
	var out AdminUser
	if err := json.Unmarshal(answer, &out); err != nil {
		return nil, fmt.Errorf("read the project's answer: %w", err)
	}
	out.Message = hide(out.Message)
	// The address comes from the project, and the panel makes a link of it.
	if u, err := url.Parse(out.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		out.URL = ""
	}
	return out, nil
}

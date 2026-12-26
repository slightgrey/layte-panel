package sites

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/jobs"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/templates"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// checkLaravel refuses a PHP version that can't run Laravel, before anything
// is created.
func (s *Service) checkLaravel(ctx context.Context, actor agent.Actor, php string) error {
	if !phpAtLeast(php, actions.LaravelMinPHP) {
		return badRequest("Laravel needs PHP %s or newer", actions.LaravelMinPHP)
	}
	var check actions.LaravelCheck
	if err := s.Agent.Call(ctx, "laravel.check", actor, actions.LaravelCheckParams{PHPVersion: php}, &check); err != nil {
		return err
	}
	if len(check.Missing) > 0 {
		return conflict("php_extensions", "PHP %s misses extensions Laravel needs (%s). An admin can add them on the server with: sudo apt install %s",
			php, strings.Join(check.Missing, ", "), strings.Join(check.Packages, " "))
	}
	return nil
}

// phpAtLeast compares PHP versions like "8.3" by number ("8.10" > "8.3").
func phpAtLeast(v, minimum string) bool {
	num := func(s string) (major, minor int) {
		a, b, _ := strings.Cut(s, ".")
		major, _ = strconv.Atoi(a)
		minor, _ = strconv.Atoi(b)
		return major, minor
	}
	a1, a2 := num(v)
	b1, b2 := num(minimum)
	return a1 > b1 || (a1 == b1 && a2 >= b2)
}

// installLaravel creates the project and turns on its scheduler, inside the
// site's creation job.
func (s *Service) installLaravel(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site, dbPassword string, undo *undoStack) error {
	j.Step("Install Laravel")
	j.Log("Creating a new Laravel project with Composer as %s (this can take a minute or two)…", site.SystemUser)
	if err := s.longCall(ctx, 10*time.Minute, "laravel.install", actor, actions.LaravelInstallParams{
		Domain: site.Domain, Username: site.SystemUser, PHPVersion: site.PHPVersion, URL: "http://" + site.Domain,
		DBName: site.DBName, DBUser: site.DBUser, DBPassword: dbPassword,
	}, nil); err != nil {
		return err
	}
	j.Step("Turn on Laravel's scheduler (cron, every minute)")
	if _, err := s.AddCron(ctx, actor, site, "* * * * *", actions.LaravelScheduleCommand(site.PHPVersion)); err != nil {
		return err
	}
	undo.push("remove cron jobs", func(ctx context.Context) error {
		return s.Agent.Call(ctx, "cron.write", actor, actions.CronWriteParams{Domain: site.Domain, Username: site.SystemUser}, nil)
	})
	return nil
}

// setAppURL keeps the app's own address in step with HTTPS: WordPress's
// home/siteurl or Laravel's APP_URL. A failure is only a warning; the site
// itself already works.
func (s *Service) setAppURL(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site, scheme string) {
	url := scheme + "://" + site.Domain
	p := actions.WPURLParams{Domain: site.Domain, Username: site.SystemUser, PHPVersion: site.PHPVersion, URL: url}
	switch {
	case site.WordPress && site.Adopted:
		j.Log("Change the WordPress address to %s under Settings → General if it isn't already.", url)
	case site.WordPress:
		j.Step("Switch WordPress to " + scheme + "://")
		if err := s.Agent.Call(ctx, "wp.set_url", actor, p, nil); err != nil {
			j.Log("Warning: couldn't update the WordPress URL (%v). Change it under Settings → General.", err)
		}
	case site.Kind == templates.KindLaravel:
		j.Step("Switch Laravel to " + scheme + "://")
		if err := s.Agent.Call(ctx, "laravel.set_url", actor, p, nil); err != nil {
			j.Log("Warning: couldn't update APP_URL (%v). Set APP_URL=%s in the site's .env.", err, url)
		}
	}
}

// moveScheduler points a Laravel site's scheduler at its new PHP version.
func (s *Service) moveScheduler(ctx context.Context, actor agent.Actor, site store.Site, from, to string) error {
	if site.Kind != templates.KindLaravel {
		return nil
	}
	n, err := s.Store.ReplaceCronCommand(ctx, site.ID, actions.LaravelScheduleCommand(from), actions.LaravelScheduleCommand(to))
	if err != nil || n == 0 {
		return err
	}
	return s.syncCron(ctx, actor, site)
}

const laravelRAMAdvice = "Give the server more RAM, or build the assets on your own computer: take /public/build out of .gitignore, run npm run build and commit the result. Layte then leaves npm out."

// publishLaravel puts the project built in dir live.
func (s *Service) publishLaravel(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site, dir string) error {
	p := actions.LaravelDeployParams{Op: "publish", Dir: dir}
	if site.App.Current.At == 0 && site.DBName != "" { // never deployed
		db, err := s.configDatabase(ctx, actor, site)
		if err != nil {
			return err
		}
		if db.name == site.DBName {
			p.StarterDB = db.name
		}
	}
	j.Step("Put the new version live and run its migrations")
	return s.switchLaravel(ctx, j, actor, site, p)
}

// rollBackLaravel swaps the live version with the previous one.
func (s *Service) rollBackLaravel(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site) error {
	j.Step("Put the previous version live")
	j.Log("The database stays as it is: migrations aren't undone.")
	return s.switchLaravel(ctx, j, actor, site, actions.LaravelDeployParams{Op: "rollback"})
}

func (s *Service) switchLaravel(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site, p actions.LaravelDeployParams) error {
	p.AppRef, p.PHPVersion, p.SSL, p.Limited = appRef(site), site.PHPVersion, site.SSL, site.OwnFPM
	var res actions.AppResult
	if err := s.longCall(ctx, actions.LaravelDeployTimeout, "laravel.deploy", actor, p, &res); err != nil {
		return err
	}
	for _, n := range res.Notes {
		j.Log("%s", n)
	}
	if res.OK {
		if res.HTTPStatus > 0 && res.HTTPStatus < 500 {
			j.Log("The home page answers (HTTP %d).", res.HTTPStatus)
		}
		return nil
	}
	if out := strings.Join(res.Output, "\n"); strings.Contains(out, "already exists") && strings.Contains(out, "42S01") {
		j.Log("The database already has a table the project wants to create. If its data isn't needed, use an empty database: create one on the Database tab and put its name, user and password in .env.")
	}
	return appFailure(j, res)
}

// LaravelAdmin says whether the site's project has an admin panel (Filament)
// Layte can create users for.
func (s *Service) LaravelAdmin(ctx context.Context, actor agent.Actor, site store.Site) (actions.LaravelAdmin, error) {
	var out actions.LaravelAdmin
	if err := s.requireApp(site, templates.KindLaravel); err != nil {
		return out, err
	}
	err := s.Agent.Call(ctx, "laravel.admin", actor, laravelRef(site), &out)
	return out, err
}

func laravelRef(site store.Site) actions.LaravelRef {
	return actions.LaravelRef{AppRef: appRef(site), PHPVersion: site.PHPVersion}
}

// NewLaravelAdmin is a created admin user, with its password (shown once).
type NewLaravelAdmin struct {
	Email     string `json:"email"`
	Allowed   bool   `json:"allowed"`
	URL       string `json:"url"`
	ModelFile string `json:"model_file"`
	Password  string `json:"-"`
}

// CreateLaravelAdmin makes a user for the project's Filament panel.
func (s *Service) CreateLaravelAdmin(ctx context.Context, actor agent.Actor, site store.Site, name, email string) (NewLaravelAdmin, error) {
	var none NewLaravelAdmin
	if err := s.requireApp(site, templates.KindLaravel); err != nil {
		return none, err
	}
	name, email = strings.TrimSpace(name), strings.TrimSpace(email)
	if validate.Title(name) != nil {
		return none, badRequest("the name must be 1-100 characters")
	}
	if err := validate.Email(email); err != nil {
		return none, badRequest("%v", err)
	}
	pw := randomPassword()
	var res actions.AdminUser
	if err := s.longCall(ctx, time.Minute, "laravel.admin_user", actor,
		actions.LaravelAdminUserParams{LaravelRef: laravelRef(site), Name: name, Email: email, Password: pw}, &res); err != nil {
		return none, err
	}
	switch res.Problem {
	case "":
		return NewLaravelAdmin{Email: email, Allowed: res.Allowed, URL: res.URL, ModelFile: res.ModelFile, Password: pw}, nil
	case "no_filament":
		return none, conflict("no_filament", "this project doesn't have Filament")
	case "no_panel":
		return none, conflict("no_panel", "Filament is there, but has no panel yet. On your computer, run php artisan filament:install --panels in the project, then deploy it")
	case "no_access_rule":
		return none, conflict("no_access_rule", "nobody could sign in yet: on a live site, Filament only lets people in if %s says who may. Add canAccessPanel() there, then deploy", res.ModelFile)
	case "exists":
		return none, conflict("user_exists", "a user with the email address %s already exists", email)
	default:
		return none, conflict("project_error", "the project couldn't create the user: %s", res.Message)
	}
}

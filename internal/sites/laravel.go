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

package sites

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/jobs"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/templates"
)

// Static and Node.js sites: files or an app instead of PHP.

const (
	defaultNode      = "24"
	defaultStart     = "start"
	defaultAppMemory = 512
)

// AppFields are the settings of a static or Node.js site a user chooses.
// Left out (nil or "") they keep their value, or get the default on create.
type AppFields struct {
	SPA      *bool  `json:"spa"`       // static
	Node     string `json:"node"`      // Node.js line, "24"
	Start    string `json:"start"`     // package.json script or file
	MemoryMB int    `json:"memory_mb"` // the app's RAM limit
	Preset   string `json:"preset"`    // Node.js, only on create (see presets)
}

// apply puts the chosen settings over app.
func (f AppFields) apply(kind string, app store.App) (store.App, error) {
	if f.Preset != "" {
		return app, badRequest("the preset is chosen when the site is created")
	}
	if kind == templates.KindStatic {
		if f.Node != "" || f.Start != "" || f.MemoryMB != 0 {
			return app, badRequest("a static site runs no app")
		}
		if f.SPA != nil {
			app.SPA = *f.SPA
		}
		return app, nil
	}
	if f.SPA != nil {
		return app, badRequest("only static sites have the single-page app option")
	}
	if f.Node != "" {
		app.Node = f.Node
	}
	if f.Start != "" {
		app.Start = f.Start
	}
	if f.MemoryMB != 0 {
		app.MemoryMB = f.MemoryMB
	}
	if err := actions.ValidateApp(app.Node, app.Start, app.MemoryMB); err != nil {
		return app, badRequest("%v", err)
	}
	return app, nil
}

// newApp is the app of a site being created.
func newApp(kind string, f *AppFields) (store.App, error) {
	app := store.App{SPA: true}
	if kind == templates.KindNode {
		app = store.App{Node: defaultNode, Start: defaultStart, MemoryMB: defaultAppMemory}
	}
	if f == nil {
		return app, nil
	}
	if f.Start != "" && f.Start != defaultStart {
		// The example app a new site starts with only knows "start".
		return app, badRequest("set the start command after the site is created, once your code is there")
	}
	if f.Preset != "" {
		setup, ok := presets[f.Preset]
		if !ok || kind != templates.KindNode {
			return app, badRequest("unknown preset %q", f.Preset)
		}
		app.Preset, app.Setup = f.Preset, setup
		f.Preset = ""
	}
	return f.apply(kind, app)
}

// NodeInfo lists the Node.js versions Layte offers.
func (s *Service) NodeInfo(ctx context.Context, actor agent.Actor) (actions.NodeInfo, error) {
	var info actions.NodeInfo
	err := s.Agent.Call(ctx, "node.info", actor, nil, &info)
	return info, err
}

func appRef(site store.Site) actions.AppRef {
	return actions.AppRef{Domain: site.Domain, Username: site.SystemUser}
}

func appStatusParams(site store.Site) actions.AppStatusParams {
	return actions.AppStatusParams{AppRef: appRef(site), Port: site.App.Port}
}

// writeApp installs the app's service (and its Node.js, if needed).
func (s *Service) writeApp(ctx context.Context, actor agent.Actor, site store.Site, starter bool) error {
	return s.longCall(ctx, 10*time.Minute, "app.write", actor, actions.AppParams{
		AppRef: appRef(site), Node: site.App.Node, Start: site.App.Start, Port: site.App.Port,
		MemoryMB: site.App.MemoryMB, Limited: site.OwnFPM, Dir: site.App.Current.Dir, Starter: starter,
	}, nil)
}

// startApp (re)starts the app and waits for its answer. If it fails, the end
// of its log goes into the job's.
func (s *Service) startApp(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site) error {
	var res actions.AppResult
	if err := s.longCall(ctx, 2*time.Minute, "app.control", actor, actions.AppControlParams{AppStatusParams: appStatusParams(site), Op: "restart"}, &res); err != nil {
		return err
	}
	if !res.OK {
		return appFailure(j, res)
	}
	j.Log("The app answers on port %d (HTTP %d).", site.App.Port, res.HTTPStatus)
	if res.HTTPStatus >= 500 {
		j.Log("Warning: its home page answers with an error. See its log on the Logs tab.")
	}
	if res.Exposed {
		j.Log("Warning: the app listens on every address of this server, so anyone could reach port %d around nginx unless the firewall blocks it. Make it listen on 127.0.0.1 (the HOST variable).", site.App.Port)
	}
	return nil
}

// appFailure puts what the app or build printed last into the job's log.
func appFailure(j *jobs.Job, res actions.AppResult) error {
	for _, line := range res.Output {
		j.Log("%s", line)
	}
	return errors.New(res.Reason)
}

// requireApp: the site is of one of these types, Layte runs it, and it is idle.
func (s *Service) requireApp(site store.Site, kinds ...string) error {
	if !slices.Contains(kinds, site.Kind) {
		return badRequest("%s is not a %s site", site.Domain, strings.Join(kinds, " or "))
	}
	return s.requireManagedActive(site)
}

// requirePHP refuses PHP features on sites without PHP.
func requirePHP(site store.Site) error {
	if !site.UsesPHP() {
		return badRequest("%s is a %s site: it has no PHP", site.Domain, site.Kind)
	}
	return nil
}

// AppStatus is how the site's app is doing now.
func (s *Service) AppStatus(ctx context.Context, actor agent.Actor, site store.Site) (actions.AppStatus, error) {
	var st actions.AppStatus
	if !slices.Contains(gitKinds, site.Kind) {
		return st, badRequest("%s is not a static, Node.js or Laravel site", site.Domain)
	}
	if err := s.Agent.Call(ctx, "app.status", actor, appStatusParams(site), &st); err != nil {
		return st, err
	}
	if site.OwnFPM { // builds run inside the login's limits
		u, err := s.Store.UserBySite(ctx, cmp.Or(site.ParentSiteID, site.ID))
		if err == nil && u.Limits.MemoryMB > 0 {
			st.PlanMemoryMB = u.Limits.MemoryMB
			st.BuildMemoryMB = min(st.BuildMemoryMB, max(u.Limits.MemoryMB-int(st.MemoryBytes>>20), 0))
		}
	}
	return st, nil
}

func (s *Service) startAppJob(ctx context.Context, kind string, actor agent.Actor, site store.Site, fn jobs.Func) (string, error) {
	jobID, err := s.Jobs.Start(kind, site.ID, actor.UserID, fn)
	if errors.Is(err, jobs.ErrSiteBusy) {
		return "", conflict("site_busy", "another job is running for %s", site.Domain)
	}
	return jobID, err
}

// SetApp starts a job that changes the site's app settings: the vhost of a
// static site, or the service of a Node.js app, which is then restarted (if
// it was running). If the app doesn't come back, the old settings do.
func (s *Service) SetApp(ctx context.Context, actor agent.Actor, site store.Site, f AppFields) (string, error) {
	if err := s.requireApp(site, templates.KindStatic, templates.KindNode); err != nil {
		return "", err
	}
	next, err := f.apply(site.Kind, site.App)
	if err != nil {
		return "", err
	}
	if next == site.App {
		return "", badRequest("nothing changed")
	}
	updated := site
	updated.App = next
	return s.startAppJob(ctx, "site.app_settings", actor, site, func(ctx context.Context, j *jobs.Job) error {
		if site.Kind == templates.KindStatic {
			j.Step("Update nginx")
			if err := s.Agent.Call(ctx, "nginx.vhost_write", actor, s.siteConfig(updated, site.SSL), nil); err != nil {
				return err // WriteConfig kept the previous vhost
			}
		} else if err := s.replaceApp(ctx, j, actor, site, updated); err != nil {
			return err
		}
		return s.Store.UpdateSiteApp(context.WithoutCancel(ctx), site.ID, func(a *store.App) {
			a.SPA, a.Node, a.Start, a.MemoryMB = next.SPA, next.Node, next.Start, next.MemoryMB
		})
	})
}

// replaceApp swaps the app's service for one with other settings, or another
// version of the code.
func (s *Service) replaceApp(ctx context.Context, j *jobs.Job, actor agent.Actor, old, next store.Site) error {
	st, err := s.AppStatus(ctx, actor, old)
	if err != nil {
		return err
	}
	j.Step("Update the app's service (Node.js " + next.App.Node + ")")
	if err := s.writeApp(ctx, actor, next, false); err != nil {
		return err
	}
	if !st.Enabled { // stopped by the user: it stays stopped
		j.Log("The app is stopped; the new settings apply when you start it.")
		return nil
	}
	j.Step("Restart the app")
	err = s.startApp(ctx, j, actor, next)
	if err == nil || old.App == next.App {
		return err
	}
	j.FailStep()
	what := "settings"
	if old.App.Current != next.App.Current {
		what = "version"
	}
	j.Step("Go back to the previous " + what)
	bg := context.WithoutCancel(ctx)
	if werr := s.writeApp(bg, actor, old, false); werr != nil {
		return fmt.Errorf("%w (and the previous %s couldn't be put back: %v)", err, what, werr)
	}
	if serr := s.startApp(bg, j, actor, old); serr != nil {
		return fmt.Errorf("%w (the previous %s is back, but the app doesn't start with it either: %v)", err, what, serr)
	}
	return fmt.Errorf("%w (the app runs with its previous %s again)", err, what)
}

// ControlApp starts a job that starts, stops or restarts the app, or moves
// it to the current release of its Node.js line (update).
func (s *Service) ControlApp(ctx context.Context, actor agent.Actor, site store.Site, op string) (string, error) {
	if err := s.requireApp(site, templates.KindNode); err != nil {
		return "", err
	}
	switch op {
	case "start", "restart":
		return s.startAppJob(ctx, "site.app_"+op, actor, site, func(ctx context.Context, j *jobs.Job) error {
			j.Step("Start the app")
			return s.startApp(ctx, j, actor, site)
		})
	case "stop":
		return s.startAppJob(ctx, "site.app_stop", actor, site, func(ctx context.Context, j *jobs.Job) error {
			j.Step("Stop the app")
			return s.Agent.Call(ctx, "app.control", actor, actions.AppControlParams{AppStatusParams: appStatusParams(site), Op: "stop"}, nil)
		})
	case "update":
		return s.startAppJob(ctx, "site.app_update", actor, site, func(ctx context.Context, j *jobs.Job) error {
			return s.replaceApp(ctx, j, actor, site, site)
		})
	}
	return "", &Error{Status: 404, Code: "not_found", Message: "no such operation"}
}

// SetAppVars starts a job that changes the app's variables and restarts it.
// The values go straight to the agent: they aren't in the job, the audit
// log or the database.
func (s *Service) SetAppVars(ctx context.Context, actor agent.Actor, site store.Site, set map[string]string, remove []string) (string, error) {
	if err := s.requireApp(site, templates.KindStatic, templates.KindNode); err != nil {
		return "", err
	}
	if len(set)+len(remove) == 0 {
		return "", badRequest("nothing changed")
	}
	if err := actions.ValidateAppVars(set, remove); err != nil {
		return "", badRequest("%v", err)
	}
	return s.startAppJob(ctx, "site.app_variables", actor, site, func(ctx context.Context, j *jobs.Job) error {
		j.Step("Save the variables")
		if err := s.Agent.Call(ctx, "app.env_set", actor, actions.AppEnvParams{AppRef: appRef(site), SecretVars: set, Remove: remove}, nil); err != nil {
			return err
		}
		if site.Kind == templates.KindStatic {
			j.Log("The next deploy builds with them.")
			return nil
		}
		return s.restartIfOn(ctx, j, actor, site)
	})
}

// restartIfOn restarts the app unless the user stopped it.
func (s *Service) restartIfOn(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site) error {
	st, err := s.AppStatus(ctx, actor, site)
	if err != nil {
		return err
	}
	if !st.Enabled {
		j.Log("The app is stopped; it sees the change when you start it.")
		return nil
	}
	j.Step("Restart the app")
	return s.startApp(ctx, j, actor, site)
}

// InstallApp starts a job that installs the packages of the uploaded app,
// runs its build script if asked, and restarts it. A site that runs a
// version from Git is switched to the uploaded files.
func (s *Service) InstallApp(ctx context.Context, actor agent.Actor, site store.Site, build bool) (string, error) {
	if err := s.requireApp(site, templates.KindNode); err != nil {
		return "", err
	}
	return s.startAppJob(ctx, "site.app_install", actor, site, func(ctx context.Context, j *jobs.Job) error {
		uploaded := site
		uploaded.App.Current = store.Deployed{}
		fromGit := site.App.Current.Dir != ""
		if !fromGit {
			// The runtime may have been updated since: the packages must match it.
			if err := s.writeApp(ctx, actor, site, false); err != nil {
				return err
			}
		}
		what := "Install the packages"
		if build {
			what += " and build"
		}
		j.Step(what)
		j.Log("The full output is on the Logs tab (deploy).")
		var res actions.AppResult
		if err := s.longCall(ctx, actions.AppBuildTimeout, "app.packages", actor, actions.AppPackagesParams{
			AppRef: appRef(site), Node: site.App.Node, Build: build, Limited: site.OwnFPM}, &res); err != nil {
			return err
		}
		if !res.OK {
			if res.OutOfRAM {
				j.Log("%s", outOfRAMAdvice)
			}
			return appFailure(j, res)
		}
		if !fromGit {
			return s.restartIfOn(ctx, j, actor, site)
		}
		if err := s.replaceApp(ctx, j, actor, site, uploaded); err != nil {
			return err
		}
		if err := s.setVersion(ctx, site, store.Deployed{}, site.App.Current); err != nil {
			return err
		}
		s.cleanVersions(ctx, j, actor, site, site.App.Current)
		return nil
	})
}

// Unpack starts a job that unpacks a .zip in the site's folder. base says
// which folder (see api.fsBase).
func (s *Service) Unpack(ctx context.Context, actor agent.Actor, site store.Site, base actions.FSParams, zip, to string) (string, error) {
	base.Op, base.Path, base.To = "unpack", zip, to
	p := actions.FSUnpackParams(base)
	if err := p.Validate(); err != nil {
		return "", badRequest("%v", err)
	}
	if !strings.HasSuffix(strings.ToLower(zip), ".zip") {
		return "", badRequest("only .zip files can be unpacked")
	}
	return s.startAppJob(ctx, "site.unpack", actor, site, func(ctx context.Context, j *jobs.Job) error {
		j.Step("Unpack " + zip)
		var res fileops.Response
		if err := s.longCall(ctx, 5*time.Minute, "fs.unpack", actor, p, &res); err != nil {
			return err
		}
		j.Log("%d files unpacked (%.1f MB).", res.Files, float64(res.Size)/(1<<20))
		return nil
	})
}

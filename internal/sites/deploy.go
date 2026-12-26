package sites

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/jobs"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/templates"
)

// Deploying static, Node.js and Laravel sites from Git.

// gitKinds are the types of sites that can be deployed from Git.
var gitKinds = []string{templates.KindStatic, templates.KindNode, templates.KindLaravel}

// Presets a Node.js site can be created with, and the script their projects
// run before a new version starts.
var presets = map[string]string{
	"shopify-app": "setup", // Shopify's template: prepares its Prisma database
	"hydrogen":    "",
}

// SourceFields say where a site is deployed from. Repo "" turns Git off
// (what is live stays).
type SourceFields struct {
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	Subdir string `json:"subdir"`
	Output string `json:"output"` // static
	Setup  string `json:"setup"`  // Node.js
}

// SetSource saves where the site is deployed from. It deploys nothing.
func (s *Service) SetSource(ctx context.Context, site store.Site, f SourceFields) error {
	if err := s.requireApp(site, gitKinds...); err != nil {
		return err
	}
	src := store.Source{}
	if repo := strings.TrimSpace(f.Repo); repo != "" {
		src = store.Source{
			Repo: repo, Branch: strings.TrimSpace(f.Branch), Subdir: strings.Trim(strings.TrimSpace(f.Subdir), "/"),
			Output: strings.Trim(strings.TrimSpace(f.Output), "/"), Setup: strings.TrimSpace(f.Setup),
		}
		if err := actions.ValidateSource(src.Repo, src.Branch, src.Subdir, src.Output, src.Setup); err != nil {
			return badRequest("%v", err)
		}
		if site.Kind != templates.KindNode && src.Setup != "" {
			return badRequest("only Node.js sites have a setup script")
		}
		if site.Kind != templates.KindStatic && src.Output != "" {
			return badRequest("only static sites have a build folder")
		}
	}
	return s.Store.UpdateSiteApp(ctx, site.ID, func(a *store.App) { a.Source = src })
}

// DeployKey returns the site's public deploy key, and makes it if needed.
func (s *Service) DeployKey(ctx context.Context, actor agent.Actor, site store.Site) (string, error) {
	if err := s.requireApp(site, gitKinds...); err != nil {
		return "", err
	}
	var res struct {
		PublicKey string `json:"public_key"`
	}
	err := s.Agent.Call(ctx, "deploy.key", actor, appRef(site), &res)
	return res.PublicKey, err
}

// Deploy starts a job that fetches the site's repository, builds it and puts
// it live. If anything fails, what was live stays (or comes back).
func (s *Service) Deploy(ctx context.Context, actor agent.Actor, site store.Site) (string, error) {
	if err := s.requireApp(site, gitKinds...); err != nil {
		return "", err
	}
	if site.App.Repo == "" {
		return "", badRequest("set the repository first")
	}
	return s.startAppJob(ctx, "site.deploy", actor, site, func(ctx context.Context, j *jobs.Job) (err error) {
		// A deploy may have finished since the request came in.
		if site, err = s.Store.SiteByID(ctx, site.ID); err != nil {
			return err
		}
		app := site.App
		id := releaseID(app)
		next := store.Deployed{Dir: actions.ReleaseDir(id, app.Subdir)}
		defer func() {
			if err != nil {
				s.cleanVersions(ctx, j, actor, site, app.Current, app.Previous)
			}
		}()

		j.Step("Fetch " + app.Repo)
		j.Log("The full output is on the Logs tab (deploy).")
		var res actions.AppResult
		if err := s.longCall(ctx, actions.DeployFetchTimeout, "deploy.fetch", actor, actions.DeployFetchParams{
			AppRef: appRef(site), Repo: app.Repo, Branch: app.Branch, Release: id, Limited: site.OwnFPM}, &res); err != nil {
			return err
		}
		if !res.OK {
			err := appFailure(j, res)
			if hint := fetchHint(app.Repo, strings.Join(res.Output, "\n")); hint != "" {
				j.Log("%s", hint)
			}
			return err
		}
		next.Commit = res.Commit
		if res.Commit != "" {
			j.Log("Commit %.7s", res.Commit)
		}

		j.Step("Install the packages and build")
		res = actions.AppResult{}
		if site.Kind == templates.KindLaravel {
			err = s.longCall(ctx, actions.AppBuildTimeout, "laravel.build", actor, actions.LaravelBuildParams{
				AppRef: appRef(site), PHPVersion: site.PHPVersion, Node: defaultNode, Dir: next.Dir, Limited: site.OwnFPM}, &res)
		} else {
			err = s.longCall(ctx, actions.AppBuildTimeout, "deploy.build", actor, actions.DeployBuildParams{
				AppRef: appRef(site), Static: site.Kind == templates.KindStatic, Node: cmp.Or(app.Node, defaultNode), // a static site only builds with it
				Dir: next.Dir, Output: app.Output, Setup: app.Setup, Limited: site.OwnFPM}, &res)
		}
		if err != nil {
			return err
		}
		if !res.OK {
			if res.OutOfRAM && site.Kind == templates.KindLaravel {
				j.Log("%s", laravelRAMAdvice)
			} else if res.OutOfRAM {
				j.Log("%s", outOfRAMAdvice)
			}
			return appFailure(j, res)
		}

		switch site.Kind {
		case templates.KindLaravel:
			if err := s.publishLaravel(ctx, j, actor, site, next.Dir); err != nil {
				return err
			}
			next.Dir = "" // it is in the site's folder now
		case templates.KindStatic:
			j.Step("Put the new version live")
			if err := s.Agent.Call(ctx, "deploy.static", actor, actions.DeployStaticParams{AppRef: appRef(site), Op: "publish", Folder: res.Folder}, nil); err != nil {
				return err
			}
			next.Dir = "" // it is public/ now
		default:
			updated := site
			updated.App.Current = next
			if err := s.replaceApp(ctx, j, actor, site, updated); err != nil {
				return err
			}
		}
		if err := s.setVersion(ctx, site, next, app.Current); err != nil {
			return err
		}
		s.cleanVersions(ctx, j, actor, site, next, app.Current)
		return nil
	})
}

// releaseID names a new version after the time, unlike the ones that exist.
func releaseID(app store.App) string {
	for t := time.Now().UTC(); ; t = t.Add(time.Second) {
		id := t.Format("20060102150405")
		if !strings.Contains(app.Current.Dir+app.Previous.Dir, id) {
			return id
		}
	}
}

const outOfRAMAdvice = "Run the build on your own computer and upload the result (node_modules stays there), or give the server more RAM."

// setVersion records what is live now, and what Roll back returns to.
func (s *Service) setVersion(ctx context.Context, site store.Site, current, previous store.Deployed) error {
	current.At = time.Now().Unix()
	return s.Store.UpdateSiteApp(context.WithoutCancel(ctx), site.ID, func(a *store.App) {
		a.Current, a.Previous, a.CanRollBack = current, previous, true
	})
}

// cleanVersions deletes the site's versions except keep. It's only clean-up.
func (s *Service) cleanVersions(ctx context.Context, j *jobs.Job, actor agent.Actor, site store.Site, keep ...store.Deployed) {
	p := actions.DeployCleanParams{AppRef: appRef(site)}
	for _, v := range keep {
		if v.Dir != "" {
			p.Keep = append(p.Keep, v.Dir)
		}
	}
	if err := s.longCall(context.WithoutCancel(ctx), 3*time.Minute, "deploy.clean", actor, p, nil); err != nil {
		j.Log("Warning: old versions in releases/ couldn't be deleted (%v).", err)
	}
}

// fetchHint explains git's usual refusals.
func fetchHint(repo, output string) string {
	has := func(texts ...string) bool {
		return slices.ContainsFunc(texts, func(t string) bool { return strings.Contains(output, t) })
	}
	switch {
	case has("Permission denied (publickey"):
		return "The repository doesn't accept this site's deploy key. On GitHub, add it under the repository's Settings → Deploy keys."
	case has("could not read Username", "Authentication failed"):
		return "This address isn't public (or doesn't exist). For a private repository, use its git@… address and add the site's deploy key to it."
	case strings.HasPrefix(repo, "git@") && has("Repository not found", "ERROR: Repository"):
		return "Check the address, and that this site's deploy key is added to that repository."
	case has("Remote branch"):
		return "Check the branch's name."
	}
	return ""
}

// RollBack starts a job that puts the previous version live again. Doing it
// twice returns to where you were.
func (s *Service) RollBack(ctx context.Context, actor agent.Actor, site store.Site) (string, error) {
	if err := s.requireApp(site, gitKinds...); err != nil {
		return "", err
	}
	if !site.App.CanRollBack {
		return "", badRequest("there is no previous version")
	}
	return s.startAppJob(ctx, "site.rollback", actor, site, func(ctx context.Context, j *jobs.Job) error {
		site, err := s.Store.SiteByID(ctx, site.ID)
		if err != nil {
			return err
		}
		app := site.App
		switch site.Kind {
		case templates.KindLaravel:
			if err := s.rollBackLaravel(ctx, j, actor, site); err != nil {
				return err
			}
		case templates.KindStatic:
			j.Step("Put the previous version live")
			if err := s.Agent.Call(ctx, "deploy.static", actor, actions.DeployStaticParams{AppRef: appRef(site), Op: "rollback"}, nil); err != nil {
				return err
			}
		default:
			back := site
			back.App.Current = app.Previous
			if err := s.replaceApp(ctx, j, actor, site, back); err != nil {
				return err
			}
		}
		if app.Previous.Commit != "" {
			j.Log("Commit %.7s is live again.", app.Previous.Commit)
		} else {
			j.Log("The files from before the first deploy are live again.")
		}
		return s.setVersion(ctx, site, app.Previous, app.Current)
	})
}

package sites

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/jobs"
	"github.com/slightgrey/layte-panel/internal/store"
)

// vhostVersion goes up when the nginx templates change in a way existing
// sites need too. Vhosts are otherwise only rewritten when a setting changes.
//
//	1: nginx's logs moved to /var/log/nginx; links to other users' files are refused
const vhostVersion = 1

var systemActor = agent.Actor{Username: "system"}

// RefreshVhosts rewrites the nginx config of every site Layte configures, once
// per vhostVersion. serve runs it in a goroutine at startup. It keeps trying
// (the agent may still be starting, or a site may be busy) every wait, up to
// tries times; what is left then waits for the next start.
func (s *Service) RefreshVhosts(ctx context.Context, tries int, wait time.Duration) {
	for i := 1; ; i++ {
		left, err := s.refreshVhosts(ctx)
		switch {
		case err != nil:
			s.Log().Warn("updating the sites' nginx configs failed", "error", err)
		case left == 0:
			return
		}
		if i == tries {
			s.Log().Error("some sites still have an old nginx config; see their jobs. Layte Panel tries again when it restarts", "sites", left)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// refreshVhosts makes one pass and returns how many sites couldn't be done.
// Doing a site twice is harmless: the agent leaves an identical config alone.
func (s *Service) refreshVhosts(ctx context.Context) (left int, err error) {
	done, err := s.Store.Setting(ctx, store.SettingVhostVersion)
	if err != nil {
		return 0, err
	}
	if v, _ := strconv.Atoi(done); v >= vhostVersion {
		return 0, nil
	}
	list, err := s.Store.ListSites(ctx)
	if err != nil {
		return 0, err
	}
	var todo []store.Site
	for _, site := range list {
		if site.LayteConfigs() && site.Status == "active" {
			todo = append(todo, site)
		}
	}
	if len(todo) > 0 {
		// Without the agent every site would only get a failed job.
		if err := s.Agent.Call(ctx, "system.info", systemActor, nil, nil); err != nil {
			return len(todo), fmt.Errorf("reach the agent: %w", err)
		}
	}
	for _, site := range todo {
		if err := s.refreshVhost(ctx, site); err != nil {
			s.Log().Warn("couldn't update the site's nginx config", "site", site.Domain, "error", err)
			left++ // one broken site never keeps the others from being updated
		}
	}
	if left > 0 || ctx.Err() != nil {
		return left, ctx.Err()
	}
	return 0, s.Store.SetSetting(ctx, store.SettingVhostVersion, strconv.Itoa(vhostVersion))
}

// refreshVhost rewrites one site's vhost in a job, so no other change to the
// site runs at the same time, and waits for it.
func (s *Service) refreshVhost(ctx context.Context, site store.Site) error {
	result := make(chan error, 1)
	_, err := s.Jobs.Start("site.nginx_refresh", site.ID, 0, func(ctx context.Context, j *jobs.Job) (err error) {
		defer func() { result <- err }()
		j.Step("Update the nginx config of " + site.Domain)
		j.Log("This version of Layte Panel has a newer nginx config for its sites.")
		cur, err := s.Store.SiteByID(ctx, site.ID) // as it is now that no other job can change it
		if err != nil {
			return err
		}
		if !cur.LayteConfigs() || cur.Status != "active" {
			return nil
		}
		return s.Agent.Call(ctx, "nginx.vhost_write", systemActor, s.siteConfig(cur, cur.SSL), nil)
	})
	if err != nil {
		return err
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return errors.New("interrupted: server shutting down")
	}
}

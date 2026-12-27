package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/selfupdate"
	"github.com/slightgrey/layte-panel/internal/system"
)

// Updating Layte Panel itself. The work is in package selfupdate; the agent
// only finds the latest release and starts the update in a systemd service of
// its own, because the update restarts the agent.

// ReleaseFinder looks up the latest published release.
type ReleaseFinder interface {
	Latest(ctx context.Context) (selfupdate.Release, error)
}

// panelUpdates remembers the last check. mu also keeps status from looking
// at an update that is just being started.
type panelUpdates struct {
	deps Deps

	mu        sync.Mutex
	latest    *selfupdate.Release
	checkedAt time.Time
}

// PanelUpdate is what the Settings card shows.
type PanelUpdate struct {
	Current string `json:"current"`
	// Supported: false on a development build, which has no newer release.
	Supported bool `json:"supported"`
	// Latest is what the last check found (null: not checked since the agent started).
	Latest    *selfupdate.Release `json:"latest"`
	CheckedAt *time.Time          `json:"checked_at"`
	Available bool                `json:"available"` // Latest is newer than Current
	// Last is the update that is running, or how the last one ended.
	Last *selfupdate.State `json:"last"`
}

func (p *panelUpdates) status(ctx context.Context, _ agent.Actor, _ agent.NoParams) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.view(ctx)
}

// view builds the status. Callers hold p.mu.
func (p *panelUpdates) view(ctx context.Context) (PanelUpdate, error) {
	last, err := p.last(ctx)
	if err != nil {
		return PanelUpdate{}, err
	}
	v := PanelUpdate{Current: p.deps.Version, Supported: selfupdate.IsRelease(p.deps.Version), Latest: p.latest, Last: last}
	if p.latest != nil {
		v.CheckedAt = &p.checkedAt
		v.Available = selfupdate.Newer(p.latest.Version, p.deps.Version)
	}
	return v, nil
}

// last reads the state file (nil: never updated from the panel).
func (p *panelUpdates) last(ctx context.Context) (*selfupdate.State, error) {
	s, err := p.readState()
	if err != nil || s == nil || s.Status != selfupdate.Running || p.unitRunning(ctx) {
		return s, err
	}
	// It says "running" but the service is gone. Read it again, in case it
	// ended just now; if not, it was cut off (say, by a reboot).
	if s, err = p.readState(); err != nil || s == nil || s.Status != selfupdate.Running {
		return s, err
	}
	if p.deps.Version == s.To { // the new version is in place, and it is what runs here
		s.Finish(nil, p.deps.Now())
	} else {
		s.Finish(errors.New("the update was interrupted; see: journalctl -u "+selfupdate.Unit), p.deps.Now())
	}
	return s, p.writeState(*s)
}

func (p *panelUpdates) readState() (*selfupdate.State, error) {
	b, err := p.deps.FS.ReadFile(selfupdate.StatePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read update state: %w", err)
	}
	var s selfupdate.State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("read update state: %w", err)
	}
	return &s, nil
}

func (p *panelUpdates) writeState(s selfupdate.State) error {
	// The parent also holds Node.js for the sites' apps: readable for all.
	if err := p.deps.FS.MkdirAll(path.Dir(selfupdate.Dir), 0o755); err != nil {
		return err
	}
	if err := p.deps.FS.MkdirAll(selfupdate.Dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return p.deps.FS.WriteFileAtomic(selfupdate.StatePath, b, 0o600)
}

// unitRunning asks systemd. `is-active` exits non-zero for anything but
// "active", so only its output counts.
func (p *panelUpdates) unitRunning(ctx context.Context) bool {
	res, _ := p.deps.Runner.Run(ctx, systemctl, "is-active", selfupdate.Unit+".service")
	switch strings.TrimSpace(string(res.Stdout)) {
	case "active", "activating", "deactivating", "reloading":
		return true
	}
	return false
}

// check asks GitHub for the latest release.
func (p *panelUpdates) check(ctx context.Context, _ agent.Actor, _ agent.NoParams) (any, error) {
	if !selfupdate.IsRelease(p.deps.Version) {
		return nil, agent.Errorf(agent.CodeInvalidParams, "this is a development build (%s); it can't update itself", p.deps.Version)
	}
	r, err := p.deps.Releases.Latest(ctx)
	if err != nil {
		return nil, agent.Errorf(updateCheckFailed, "%v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latest, p.checkedAt = &r, p.deps.Now().UTC()
	return p.view(ctx)
}

// Error codes of the panel update actions.
const (
	updateCheckFailed = "update_check_failed"
	updateRunning     = "update_running"
	updateChanged     = "update_changed"
	updateNotStarted  = "update_not_started"
)

// PanelUpdateParams says which version the admin agreed to. It never chooses
// what gets installed: that is always the latest release, looked up here.
type PanelUpdateParams struct {
	Version string `json:"version"`
}

func (p PanelUpdateParams) Validate() error { return selfupdate.CheckVersion(p.Version) }

// start begins the update and returns at once.
func (p *panelUpdates) start(ctx context.Context, _ agent.Actor, params PanelUpdateParams) (any, error) {
	r, err := p.deps.Releases.Latest(ctx)
	if err != nil {
		return nil, agent.Errorf(updateCheckFailed, "%v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latest, p.checkedAt = &r, p.deps.Now().UTC()
	if !selfupdate.Newer(r.Version, p.deps.Version) {
		return nil, agent.Errorf(updateChanged, "there is no newer release than the installed version %s", p.deps.Version)
	}
	if params.Version != r.Version {
		return nil, agent.Errorf(updateChanged, "the latest release is now v%s, not v%s; check it and try again", r.Version, params.Version)
	}
	last, err := p.last(ctx)
	if err != nil {
		return nil, err
	}
	if (last != nil && last.Status == selfupdate.Running) || p.unitRunning(ctx) {
		return nil, agent.Errorf(updateRunning, "an update is already running")
	}

	s := selfupdate.State{Status: selfupdate.Running, From: p.deps.Version, To: r.Version, Step: "Starting", StartedAt: p.deps.Now().UTC()}
	if err := p.writeState(s); err != nil {
		return nil, fmt.Errorf("write update state: %w", err)
	}
	// --service-type=exec: systemd-run returns once the program has started.
	res, err := p.deps.Runner.RunCmd(ctx, system.Cmd{Bin: systemdRunBin, Args: []string{
		"--quiet", "--collect", "--service-type=exec", "--unit=" + selfupdate.Unit, "--description=Layte Panel update",
		"--", p.deps.SelfBin, "self-update", "--version", r.Version}})
	if err != nil {
		err := agent.Errorf(updateNotStarted, "couldn't start the update: %s", failure(res, err, 3))
		s.Finish(errors.New(err.Message), p.deps.Now())
		p.writeState(s) // best effort; the error below says it all
		return nil, err
	}
	return p.view(ctx)
}

// Dev and tests: a newer release always exists, and updating to it only
// writes the outcome (the running version doesn't change).

type devReleases struct{}

func (devReleases) Latest(context.Context) (selfupdate.Release, error) {
	return selfupdate.Release{Version: "1.1.0", URL: "https://github.com/slightgrey/layte-panel/releases",
		PublishedAt: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}, nil
}

func fakeSelfUpdate(root system.FS) error {
	b, err := root.ReadFile(selfupdate.StatePath)
	if err != nil {
		return err
	}
	var s selfupdate.State
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	s.Finish(nil, time.Now())
	if b, err = json.Marshal(s); err != nil {
		return err
	}
	return root.WriteFileAtomic(selfupdate.StatePath, b, 0o600)
}

package actions

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/selfupdate"
	"github.com/slightgrey/layte-panel/internal/system"
)

type fakeReleases struct {
	version string
	err     error
}

func (f fakeReleases) Latest(context.Context) (selfupdate.Release, error) {
	return selfupdate.Release{Version: f.version}, f.err
}

func TestPanelUpdateStart(t *testing.T) {
	ctx := context.Background()
	d := devDeps(t)
	runner := d.Runner.(*system.FakeRunner)
	p := &panelUpdates{deps: d}

	v, err := p.status(ctx, agent.Actor{}, agent.NoParams{})
	if err != nil {
		t.Fatal(err)
	}
	if st := v.(PanelUpdate); st.Current != "1.0.0" || st.Latest != nil || st.Available || st.Last != nil {
		t.Errorf("before a check: %+v", st)
	}
	if v, err = p.check(ctx, agent.Actor{}, agent.NoParams{}); err != nil || !v.(PanelUpdate).Available {
		t.Fatalf("check: %+v, %v", v, err)
	}
	if v, err = p.start(ctx, agent.Actor{}, PanelUpdateParams{Version: "1.1.0"}); err != nil {
		t.Fatal(err)
	}
	if last := v.(PanelUpdate).Last; last == nil || last.Status != selfupdate.Succeeded || last.From != "1.0.0" || last.To != "1.1.0" {
		t.Errorf("last = %+v", last)
	}
	// In a service of its own, and it returns at once (no --wait).
	i := slices.IndexFunc(runner.Cmds, func(c system.Cmd) bool { return c.Bin == systemdRunBin })
	if i < 0 {
		t.Fatal("no systemd-run")
	}
	args := runner.Cmds[i].Args
	if !slices.Contains(args, "--unit=layte-self-update") || slices.Contains(args, "--wait") ||
		!slices.Equal(args[slices.Index(args, "--")+1:], []string{devSelfBin, "self-update", "--version", "1.1.0"}) {
		t.Errorf("args = %q", args)
	}
}

func TestPanelUpdateRefused(t *testing.T) {
	tests := []struct {
		name, current, latest, asked, code string
		err                                error
		running                            bool
	}{
		{name: "no newer release", current: "1.1.0", latest: "1.1.0", asked: "1.1.0", code: updateChanged},
		{name: "never a downgrade", current: "1.2.0", latest: "1.1.0", asked: "1.1.0", code: updateChanged},
		{name: "not the version shown", current: "1.0.0", latest: "1.2.0", asked: "1.1.0", code: updateChanged},
		{name: "development build", current: "dev", latest: "1.1.0", asked: "1.1.0", code: updateChanged},
		{name: "GitHub is down", current: "1.0.0", asked: "1.1.0", err: errors.New("GitHub answered 502"), code: updateCheckFailed},
		{name: "already running", current: "1.0.0", latest: "1.1.0", asked: "1.1.0", running: true, code: updateRunning},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := devDeps(t)
			d.Version, d.Releases = tt.current, fakeReleases{tt.latest, tt.err}
			runner := &system.FakeRunner{Handle: func(c system.Cmd) (system.Result, error) {
				if tt.running {
					return system.Result{Stdout: []byte("active\n")}, nil
				}
				return system.Result{Stdout: []byte("inactive\n")}, &system.ExitError{Bin: c.Bin, ExitCode: 3}
			}}
			d.Runner = runner
			_, err := (&panelUpdates{deps: d}).start(context.Background(), agent.Actor{}, PanelUpdateParams{Version: tt.asked})
			if !agent.IsCode(err, tt.code) {
				t.Errorf("err = %v, want code %s", err, tt.code)
			}
			for _, c := range runner.CallList() {
				if strings.HasPrefix(c, systemdRunBin) {
					t.Errorf("started anyway: %s", c)
				}
			}
		})
	}
}

// An update that was cut off must not look like it runs forever.
func TestPanelUpdateInterrupted(t *testing.T) {
	for _, tt := range []struct{ version, unit, want string }{
		{"1.0.0", "active", selfupdate.Running},
		{"1.0.0", "activating", selfupdate.Running},
		{"1.0.0", "inactive", selfupdate.Failed},
		{"1.1.0", "inactive", selfupdate.Succeeded}, // the new version is what answers
	} {
		d := devDeps(t)
		d.Version = tt.version
		d.Runner = &system.FakeRunner{Handle: func(system.Cmd) (system.Result, error) {
			return system.Result{Stdout: []byte(tt.unit + "\n")}, nil
		}}
		p := &panelUpdates{deps: d}
		if err := p.writeState(selfupdate.State{Status: selfupdate.Running, From: "1.0.0", To: "1.1.0", StartedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		s, err := p.last(context.Background())
		if err != nil || s.Status != tt.want {
			t.Errorf("%s with unit %s: %+v, %v", tt.version, tt.unit, s, err)
		}
		b, _ := d.FS.ReadFile(selfupdate.StatePath)
		var saved selfupdate.State
		if json.Unmarshal(b, &saved); saved.Status != tt.want {
			t.Errorf("saved %q, want %q", saved.Status, tt.want)
		}
	}
}

func TestPanelUpdateNotStarted(t *testing.T) {
	d := devDeps(t)
	d.Runner = &system.FakeRunner{Handle: func(c system.Cmd) (system.Result, error) {
		return system.Result{Stderr: []byte("Failed to start transient service unit")}, &system.ExitError{Bin: c.Bin, ExitCode: 1}
	}}
	p := &panelUpdates{deps: d}
	if _, err := p.start(context.Background(), agent.Actor{}, PanelUpdateParams{Version: "1.1.0"}); !agent.IsCode(err, updateNotStarted) {
		t.Errorf("err = %v", err)
	}
	if s, _ := p.readState(); s == nil || s.Status != selfupdate.Failed {
		t.Errorf("state = %+v", s)
	}
}

package selfupdate

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/system"
)

// host is a fake server: real files in a temp dir, and systemctl calls that
// "start" whatever binary is installed.
type host struct {
	t       *testing.T
	dir     string
	u       *Updater
	runner  *system.FakeRunner
	self    string            // the new version's file
	running string            // content of the binary the services run ("" = stopped)
	broken  map[string]bool   // binaries that never become healthy
	fail    map[string]string // systemctl args → error output
}

const oldBin, newBin = "binary 0.1.0", "binary 0.2.0"

func newHost(t *testing.T) *host {
	t.Helper()
	dir := t.TempDir()
	h := &host{t: t, dir: dir, running: oldBin, broken: map[string]bool{}, fail: map[string]string{}}
	for _, d := range []string{"bin", "units", "data", "update"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.write("bin/layte", oldBin)
	h.write("units/layte.service", marker+" — old panel unit")
	h.write("units/layte-agent.service", marker+" — old agent unit")
	h.write("data/layte.db", "old data")
	h.write("update/new-layte", newBin)
	h.self = filepath.Join(dir, "update", "new-layte")
	h.runner = &system.FakeRunner{Handle: h.systemctl}
	h.u = &Updater{
		Dir: filepath.Join(dir, "update"), Bin: filepath.Join(dir, "bin", "layte"), UnitDir: filepath.Join(dir, "units"),
		Etc: "/etc/layte", DBPath: filepath.Join(dir, "data", "layte.db"),
		Runner: h.runner, Healthy: h.healthy, Chown: func(*os.File) error { return nil },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now, Output: io.Discard,
		HealthTimeout: 20 * time.Millisecond, HealthEvery: time.Millisecond,
	}
	return h
}

func (h *host) write(name, content string) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, name), []byte(content), 0o644); err != nil {
		h.t.Fatal(err)
	}
}

func (h *host) read(name string) string {
	b, err := os.ReadFile(filepath.Join(h.dir, name))
	if err != nil {
		return "missing"
	}
	return string(b)
}

func (h *host) systemctl(c system.Cmd) (system.Result, error) {
	if msg, ok := h.fail[strings.Join(c.Args, " ")]; ok {
		return system.Result{Stderr: []byte(msg)}, &system.ExitError{Bin: c.Bin, ExitCode: 1, Stderr: msg}
	}
	switch c.Args[0] {
	case "stop":
		h.running = ""
	case "start", "restart":
		h.running = h.read("bin/layte")
		if h.running == newBin { // the new version migrates the database on start
			h.write("data/layte.db", "migrated data")
			h.write("data/layte.db-wal", "new journal")
		}
	}
	return system.Result{}, nil
}

func (h *host) healthy(_ context.Context, version string) error {
	if h.running != "binary "+version || h.broken[h.running] {
		return errors.New("connection refused")
	}
	return nil
}

func (h *host) apply() (State, error) {
	h.t.Helper()
	err := h.u.Apply(context.Background(), h.self, "0.1.0", "0.2.0")
	s, lerr := loadState(h.u.statePath())
	if lerr != nil {
		h.t.Fatal(lerr)
	}
	if s.FinishedAt == nil || s.Step != "" || (err == nil) != (s.Status == Succeeded) {
		h.t.Errorf("state doesn't match err %v: %+v", err, s)
	}
	return s, err
}

// checkOld fails unless everything is as before the update.
func (h *host) checkOld() {
	h.t.Helper()
	for name, want := range map[string]string{
		"bin/layte": oldBin, "units/layte.service": marker + " — old panel unit", "units/layte-agent.service": marker + " — old agent unit",
		"data/layte.db": "old data", "data/layte.db-wal": "missing",
	} {
		if got := h.read(name); got != want {
			h.t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if h.running != oldBin {
		h.t.Errorf("running %q, want the old version", h.running)
	}
}

func TestApply(t *testing.T) {
	h := newHost(t)
	s, err := h.apply()
	if err != nil {
		t.Fatal(err)
	}
	if s.RolledBack || s.From != "0.1.0" || s.To != "0.2.0" {
		t.Errorf("state = %+v", s)
	}
	if h.read("bin/layte") != newBin || h.running != newBin || h.read("data/layte.db") != "migrated data" {
		t.Errorf("not updated: binary %q, running %q, db %q", h.read("bin/layte"), h.running, h.read("data/layte.db"))
	}
	if !strings.Contains(h.read("units/layte.service"), "\nExecStart="+h.u.Bin+" serve --config /etc/layte/config.toml\n") {
		t.Errorf("unit:\n%s", h.read("units/layte.service"))
	}
	if h.read("update/previous/layte") != oldBin || h.read("update/previous/layte.db") != "old data" {
		t.Error("the previous version wasn't kept")
	}
	// The panel stops before the copy; units are loaded before the restart.
	calls := h.runner.CallList()
	want := []string{"stop layte.service", "daemon-reload", "restart layte-agent.service layte.service"}
	for i, w := range want {
		want[i] = systemctl + " " + w
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q", calls)
	}

	// The next update replaces the kept copy.
	h.write("bin/layte", oldBin)
	h.running = oldBin
	if _, err := h.apply(); err != nil {
		t.Errorf("second update: %v", err)
	}
}

func TestApplyRollsBack(t *testing.T) {
	restart := "restart layte-agent.service layte.service"
	tests := map[string]func(*host){
		"never healthy":    func(h *host) { h.broken[newBin] = true },
		"crashes later":    func(h *host) { n := 0; h.u.Healthy = crashAfter(h, &n) },
		"no reset-failed":  func(h *host) { h.broken[newBin] = true; h.fail["reset-failed layte-agent.service layte.service"] = "x" },
		"restart fails":    func(h *host) { h.failOnce(restart) },
		"daemon-reload":    func(h *host) { h.failOnce("daemon-reload") },
		"new file missing": func(h *host) { h.self += "-gone" },
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			breakIt(h)
			s, err := h.apply()
			if err == nil {
				t.Fatal("no error")
			}
			if !s.RolledBack {
				t.Errorf("not rolled back: %+v", s)
			}
			h.checkOld()
		})
	}
}

// crashAfter: the new version answers its first health check only.
func crashAfter(h *host, n *int) func(context.Context, string) error {
	return func(ctx context.Context, v string) error {
		if v == "0.2.0" {
			if *n++; *n > 1 {
				return errors.New("crashed")
			}
		}
		return h.healthy(ctx, v)
	}
}

// failOnce makes one systemctl command fail the first time it runs.
func (h *host) failOnce(args string) {
	done := false
	h.runner.Handle = func(c system.Cmd) (system.Result, error) {
		if !done && strings.Join(c.Args, " ") == args {
			done = true
			return system.Result{}, &system.ExitError{Bin: c.Bin, ExitCode: 1}
		}
		return h.systemctl(c)
	}
}

// Refused before anything is touched, or undone before anything is installed.
func TestApplyChangesNothing(t *testing.T) {
	tests := map[string]func(*host){
		"foreign unit":     func(h *host) { h.write("units/layte.service", "[Unit]\n") },
		"panel is down":    func(h *host) { h.broken[oldBin] = true },
		"no database":      func(h *host) { os.Remove(h.u.DBPath) },
		"can't be stopped": func(h *host) { h.fail["stop layte.service"] = "timeout" },
	}
	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			breakIt(h)
			unit, db := h.read("units/layte.service"), h.read("data/layte.db")
			s, err := h.apply()
			if err == nil || !strings.Contains(s.Error, "Nothing was changed") || s.RolledBack {
				t.Fatalf("err = %v, state %+v", err, s)
			}
			if h.read("bin/layte") != oldBin || h.read("units/layte.service") != unit || h.read("data/layte.db") != db || h.running != oldBin {
				t.Error("something changed")
			}
		})
	}
}

// A compromised panel user must not make root copy another file.
func TestDatabaseSymlinkRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symlinks")
	}
	h := newHost(t)
	h.write("secret", "root only")
	if err := os.Symlink(filepath.Join(h.dir, "secret"), h.u.DBPath+"-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.apply(); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("err = %v", err)
	}
	if got := h.read("update/previous/layte.db-wal"); got != "missing" {
		t.Errorf("copied %q", got)
	}
	if h.running != oldBin {
		t.Error("the panel wasn't started again")
	}
}

func TestFailedRollbackSaysWhereTheBackupIs(t *testing.T) {
	h := newHost(t)
	h.broken[newBin], h.broken[oldBin] = true, false
	h.u.Chown = func(*os.File) error { return errors.New("no user layte") }
	s, _ := h.apply()
	if s.RolledBack || !strings.Contains(s.Error, h.u.backupDir()) || !strings.Contains(s.Error, "no user layte") {
		t.Errorf("state = %+v", s)
	}
}

type fakeSource struct{ err error }

func (fakeSource) Latest(context.Context) (Release, error) { return Release{Version: "0.2.0"}, nil }
func (f fakeSource) Fetch(_ context.Context, _, dir string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	bin := filepath.Join(dir, "layte")
	return bin, os.WriteFile(bin, []byte(newBin), 0o700)
}

func TestFetchStage(t *testing.T) {
	tests := []struct {
		name, to    string
		sourceErr   error
		versionOut  string
		applyErr    error
		wantErr     string
		wantApplied bool
	}{
		{name: "good", to: "0.2.0", versionOut: "layte 0.2.0\n", wantApplied: true},
		{name: "older", to: "0.0.9", wantErr: "isn't newer"},
		{name: "download fails", to: "0.2.0", sourceErr: errors.New("checksum mismatch"), wantErr: "checksum mismatch"},
		{name: "wrong version inside", to: "0.2.0", versionOut: "layte 0.1.5\n", wantErr: "not version 0.2.0"},
		{name: "new one gives up early", to: "0.2.0", versionOut: "layte 0.2.0\n", applyErr: errors.New("exited 2"), wantErr: "couldn't install itself", wantApplied: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHost(t)
			h.u.Source = fakeSource{tt.sourceErr}
			applied := false
			h.runner.Handle = func(c system.Cmd) (system.Result, error) {
				if slices.Equal(c.Args, []string{"version"}) {
					return system.Result{Stdout: []byte(tt.versionOut)}, nil
				}
				applied = slices.Equal(c.Args, []string{"self-update", "--apply", "--from", "0.1.0"})
				return system.Result{}, tt.applyErr
			}
			err := h.u.Fetch(context.Background(), "0.1.0", tt.to)
			if applied != tt.wantApplied {
				t.Errorf("applied = %v", applied)
			}
			if h.read("update/new/layte") != "missing" {
				t.Error("the download wasn't cleaned up")
			}
			if tt.wantErr == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			s, _ := loadState(h.u.statePath())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) || s.Status != Failed || !strings.Contains(s.Error, tt.wantErr) {
				t.Errorf("err = %v, state %+v", err, s)
			}
		})
	}
}

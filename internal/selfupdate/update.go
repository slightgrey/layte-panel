package selfupdate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/system"
)

const systemctl = "/usr/bin/systemctl"

// The files SQLite may keep next to a database. After a clean stop only the
// first one exists.
var dbSuffixes = []string{"", "-wal", "-shm"}

// Source is where releases come from (GitHub; tests use a fake).
type Source interface {
	Latest(ctx context.Context) (Release, error)
	Fetch(ctx context.Context, version, dir string) (string, error)
}

// Updater does the work, as root. The fields are what tests replace.
type Updater struct {
	Dir     string // Dir
	Bin     string // /usr/local/bin/layte
	UnitDir string // /etc/systemd/system
	Etc     string // /etc/layte
	DBPath  string // /var/lib/layte/layte.db
	Source  Source
	Runner  system.Runner
	// Healthy checks once that both services answer and run this version.
	Healthy func(ctx context.Context, version string) error
	// Chown gives a restored database file back to the panel's user.
	Chown func(f *os.File) error
	Log   *slog.Logger
	// Output gets the new version's own log lines (stderr, so the journal).
	Output io.Writer
	Now    func() time.Time

	// How long to wait for a started version, how often to ask, and how long
	// it must then stay up.
	HealthTimeout, HealthEvery, SettleTime time.Duration
}

func (u *Updater) statePath() string { return filepath.Join(u.Dir, "state.json") }
func (u *Updater) newDir() string    { return filepath.Join(u.Dir, "new") }
func (u *Updater) backupDir() string { return filepath.Join(u.Dir, "previous") }

// step records what is being done. The state file is only for showing
// progress, so a failed write doesn't stop the update.
func (u *Updater) step(s *State, name string) {
	s.Step = name
	u.Log.Info("update", "step", name, "from", s.From, "to", s.To)
	if err := saveState(u.statePath(), *s); err != nil {
		u.Log.Warn("save update state", "err", err)
	}
}

func (u *Updater) finish(s *State, err error) error {
	s.Finish(err, u.Now())
	if serr := saveState(u.statePath(), *s); serr != nil {
		u.Log.Error("save update state", "err", serr)
	}
	return err
}

// Fetch is stage 1, run by the installed version: download the new one,
// check it, and let it install itself. Nothing is changed before that.
func (u *Updater) Fetch(ctx context.Context, from, to string) error {
	// The parent also holds Node.js for the sites' apps, so it must stay
	// readable for everyone; only the update folder itself is private.
	if err := os.MkdirAll(filepath.Dir(u.Dir), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(u.Dir, 0o700); err != nil {
		return err
	}
	s := State{Status: Running, From: from, To: to, StartedAt: u.Now().UTC()}
	if !Newer(to, from) {
		return u.finish(&s, fmt.Errorf("%s isn't newer than the installed version %s", to, from))
	}
	u.step(&s, "Downloading v"+to)
	bin, err := u.fetchNew(ctx, to)
	defer os.RemoveAll(u.newDir())
	if err != nil {
		return u.finish(&s, err)
	}
	// These arguments are a contract between versions: an older layte calls
	// a newer one, so they must keep working.
	res, err := u.Runner.Run(ctx, bin, "self-update", "--apply", "--from", from)
	if out := res.Output(); out != "" {
		fmt.Fprintln(u.Output, out)
	}
	if err == nil {
		return nil
	}
	// Normally the new version recorded what went wrong. If it didn't even
	// get that far, do it here.
	if now, lerr := loadState(u.statePath()); lerr == nil && now.Status == Failed {
		return errors.New(now.Error)
	}
	return u.finish(&s, fmt.Errorf("the new version couldn't install itself: %w", err))
}

func (u *Updater) fetchNew(ctx context.Context, to string) (string, error) {
	if err := os.RemoveAll(u.newDir()); err != nil {
		return "", err
	}
	if err := os.Mkdir(u.newDir(), 0o700); err != nil {
		return "", err
	}
	bin, err := u.Source.Fetch(ctx, to, u.newDir())
	if err != nil {
		return "", err
	}
	res, err := u.Runner.Run(ctx, bin, "version")
	if err != nil {
		return "", fmt.Errorf("the downloaded version doesn't run on this server: %w", err)
	}
	if got := strings.TrimSpace(string(res.Stdout)); got != "layte "+to {
		return "", fmt.Errorf("the download says it is %q, not version %s", got, to)
	}
	return bin, nil
}

// Apply is stage 2, run by the new version (self is its own file): replace
// the installed one, and go back to it if the new one isn't healthy.
func (u *Updater) Apply(ctx context.Context, self, from, to string) error {
	s, err := loadState(u.statePath())
	if err != nil || s.Status != Running {
		s = State{Status: Running, StartedAt: u.Now().UTC()}
	}
	s.From, s.To = from, to
	if !Newer(to, from) {
		return u.finish(&s, fmt.Errorf("%s isn't newer than the installed version %s", to, from))
	}

	u.step(&s, "Checking the installed version")
	if err := u.preflight(ctx, from); err != nil {
		return u.finish(&s, fmt.Errorf("%w. Nothing was changed; update with the installer instead", err))
	}

	u.step(&s, "Backing up v"+from)
	if err := u.backupProgram(); err != nil {
		return u.finish(&s, fmt.Errorf("back up the installed version: %w. Nothing was changed", err))
	}
	// The panel is stopped before its database is copied, so the copy is
	// complete. Sites don't depend on it and keep running.
	err = u.systemctl(ctx, "stop", "layte.service")
	if err == nil {
		err = u.backupDB()
	}
	if err != nil {
		err = fmt.Errorf("back up the panel's database: %w. Nothing was changed", err)
		if serr := u.systemctl(ctx, "start", "layte.service"); serr != nil {
			err = fmt.Errorf("%w; and the panel didn't start again: %w", err, serr)
		}
		return u.finish(&s, err)
	}

	u.step(&s, "Installing v"+to)
	err = u.install(ctx, self)
	if err == nil {
		u.step(&s, "Waiting for v"+to+" to start")
		err = u.waitHealthy(ctx, to)
	}
	if err == nil {
		return u.finish(&s, nil)
	}

	u.Log.Error("update failed, going back", "err", err)
	u.step(&s, "Going back to v"+from)
	if rerr := u.rollback(ctx, from); rerr != nil {
		return u.finish(&s, fmt.Errorf("%w. Going back to v%s failed too: %w. The previous version and database are in %s", err, from, rerr, u.backupDir()))
	}
	s.RolledBack = true
	return u.finish(&s, err)
}

// preflight refuses, before anything changes, an installation this can't
// update safely: units that aren't Layte's own, another database path, or a
// panel that isn't healthy to begin with (a rollback couldn't be checked).
func (u *Updater) preflight(ctx context.Context, from string) error {
	for _, name := range unitNames {
		b, err := os.ReadFile(filepath.Join(u.UnitDir, name))
		if err != nil {
			return fmt.Errorf("read the systemd unit: %w", err)
		}
		if !strings.HasPrefix(string(b), marker) {
			return fmt.Errorf("%s wasn't written by Layte Panel", name)
		}
	}
	for _, f := range []string{u.Bin, u.DBPath} {
		if fi, err := os.Lstat(f); err != nil {
			return err
		} else if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s isn't a regular file", f)
		}
	}
	if err := u.Healthy(ctx, from); err != nil {
		return fmt.Errorf("the installed version doesn't answer as expected: %w", err)
	}
	return nil
}

// backupProgram keeps the binary and units (replacing the last update's).
func (u *Updater) backupProgram() error {
	if err := os.RemoveAll(u.backupDir()); err != nil {
		return err
	}
	if err := os.Mkdir(u.backupDir(), 0o700); err != nil {
		return err
	}
	if err := copyFile(u.Bin, filepath.Join(u.backupDir(), "layte"), 0o700); err != nil {
		return err
	}
	for _, name := range unitNames {
		if err := copyFile(filepath.Join(u.UnitDir, name), filepath.Join(u.backupDir(), name), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// The database's folder belongs to the unprivileged panel user, and this runs
// as root. If the panel were ever compromised, a symlink there must not make
// root read or overwrite some other file. So both functions below go through
// an os.Root, which can't leave the folder.

func (u *Updater) backupDB() error {
	root, err := os.OpenRoot(filepath.Dir(u.DBPath))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, suffix := range dbSuffixes {
		name := filepath.Base(u.DBPath) + suffix
		fi, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("%s isn't a regular file", name)
		}
		src, err := root.Open(name)
		if err != nil {
			return err
		}
		dst, err := os.OpenFile(filepath.Join(u.backupDir(), "layte.db"+suffix), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			src.Close()
			return err
		}
		err = copyAndSync(dst, src)
		src.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (u *Updater) restoreDB() error {
	root, err := os.OpenRoot(filepath.Dir(u.DBPath))
	if err != nil {
		return err
	}
	defer root.Close()
	base := filepath.Base(u.DBPath)
	perm := fs.FileMode(0o600)
	if fi, err := root.Lstat(base); err == nil && fi.Mode().IsRegular() {
		perm = fi.Mode().Perm() // as it was
	}
	// First copy next to the database, then swap, so a full disk can't leave
	// the panel without one.
	const tmp = ".layte-restore"
	var restore []string
	for _, suffix := range dbSuffixes {
		src, err := os.Open(filepath.Join(u.backupDir(), "layte.db"+suffix))
		if errors.Is(err, fs.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			return err
		}
		root.Remove(tmp + suffix) // left over from an earlier try
		dst, err := root.OpenFile(tmp+suffix, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			src.Close()
			return err
		}
		if err = errors.Join(u.Chown(dst), dst.Chmod(perm)); err != nil {
			dst.Close()
		} else {
			err = copyAndSync(dst, src)
		}
		src.Close()
		if err != nil {
			return err
		}
		restore = append(restore, suffix)
	}
	// The new version's journal files don't belong to the old database.
	for _, suffix := range dbSuffixes {
		if err := root.Remove(base + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, suffix := range restore {
		if err := root.Rename(tmp+suffix, base+suffix); err != nil {
			return err
		}
	}
	return nil
}

// install puts the new binary and units in place and starts them.
func (u *Updater) install(ctx context.Context, self string) error {
	if err := replaceFile(self, u.Bin, 0o755); err != nil {
		return fmt.Errorf("install the new version: %w", err)
	}
	for _, name := range unitNames {
		b, err := renderUnit(name, u.Bin, u.Etc)
		if err != nil {
			return err
		}
		if err := writeAtomic(filepath.Join(u.UnitDir, name), b, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	return u.start(ctx)
}

// start loads the units and restarts both services.
func (u *Updater) start(ctx context.Context) error {
	if err := u.systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	return u.systemctl(ctx, append([]string{"restart"}, unitNames...)...)
}

// rollback puts the previous binary, units and database back. The database
// too: a new version may have changed its tables when it started.
func (u *Updater) rollback(ctx context.Context, from string) error {
	if err := u.systemctl(ctx, append([]string{"stop"}, unitNames...)...); err != nil {
		return err
	}
	if err := replaceFile(filepath.Join(u.backupDir(), "layte"), u.Bin, 0o755); err != nil {
		return err
	}
	for _, name := range unitNames {
		if err := replaceFile(filepath.Join(u.backupDir(), name), filepath.Join(u.UnitDir, name), 0o644); err != nil {
			return err
		}
	}
	if err := u.restoreDB(); err != nil {
		return fmt.Errorf("restore the database: %w", err)
	}
	// A version that kept crashing may have used up systemd's restart limit.
	u.systemctl(ctx, append([]string{"reset-failed"}, unitNames...)...)
	if err := u.start(ctx); err != nil {
		return err
	}
	return u.waitHealthy(ctx, from)
}

// waitHealthy waits until version answers, and still does a moment later (a
// service that crashes right after its start is not healthy).
func (u *Updater) waitHealthy(ctx context.Context, version string) error {
	deadline := time.Now().Add(u.HealthTimeout)
	for {
		err := u.Healthy(ctx, version)
		if err == nil {
			if err = sleep(ctx, u.SettleTime); err != nil {
				return err
			}
			if err = u.Healthy(ctx, version); err == nil {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("v%s didn't start properly: %w (its log: journalctl -u layte -u layte-agent)", version, err)
		}
		if err := sleep(ctx, u.HealthEvery); err != nil {
			return err
		}
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// systemctl waits up to 2 minutes: stopping the panel lets requests finish,
// and systemd itself gives a service 90 seconds.
func (u *Updater) systemctl(ctx context.Context, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := u.Runner.Run(ctx, systemctl, args...)
	if err != nil {
		return fmt.Errorf("systemctl %s: %w (%s)", strings.Join(args, " "), err, res.Output())
	}
	return nil
}

// copyAndSync copies src to dst, flushes it to disk and closes dst.
func copyAndSync(dst *os.File, src io.Reader) error {
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	if err := dst.Sync(); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

// copyFile copies to a new file; dst must not exist.
func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	return copyAndSync(out, in)
}

// replaceFile copies src next to dst and renames it over dst. A running
// program can be replaced this way: it keeps using the old file.
func replaceFile(src, dst string, perm os.FileMode) error {
	tmp := dst + ".layte-new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := copyFile(src, tmp, perm); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil { // the umask may have narrowed it
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

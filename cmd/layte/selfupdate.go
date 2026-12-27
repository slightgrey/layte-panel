package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/config"
	"github.com/slightgrey/layte-panel/internal/selfupdate"
	"github.com/slightgrey/layte-panel/internal/system"
)

// runSelfUpdate updates Layte Panel itself. The agent starts it in a systemd
// service of its own (panel.update action):
//
//	layte self-update --version X.Y.Z    the installed version: download X.Y.Z, then run its
//	layte self-update --apply --from A   the new version: replace A, or go back to it
func runSelfUpdate(args []string) error {
	fs := flag.NewFlagSet("self-update", flag.ExitOnError)
	to := fs.String("version", "", "release to install (X.Y.Z)")
	apply := fs.Bool("apply", false, "install this binary (called by the installed version)")
	from := fs.String("from", "", "with --apply: the installed version")
	fs.Parse(args)

	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return errors.New("self-update runs as root on Linux; the panel starts it (Settings → Layte Panel updates)")
	}
	cfg, err := config.Load(config.DefaultPath, false)
	if err != nil {
		return err
	}
	u := &selfupdate.Updater{
		Dir:           selfupdate.Dir,
		Bin:           "/usr/local/bin/layte",
		UnitDir:       "/etc/systemd/system",
		Etc:           filepath.Dir(config.DefaultPath),
		DBPath:        cfg.DBPath(),
		Source:        selfupdate.NewGitHub(),
		Runner:        system.ExecRunner{},
		Healthy:       func(ctx context.Context, v string) error { return panelHealthy(ctx, cfg, v) },
		Chown:         chownLayte,
		Log:           newLogger(false),
		Output:        os.Stderr,
		Now:           time.Now,
		HealthTimeout: 90 * time.Second,
		HealthEvery:   500 * time.Millisecond,
		SettleTime:    4 * time.Second,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if !*apply {
		if err := selfupdate.CheckVersion(*to); err != nil {
			return err
		}
		return u.Fetch(ctx, version, *to)
	}
	if err := selfupdate.CheckVersion(*from); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return u.Apply(ctx, self, *from, version)
}

// panelHealthy checks that the panel answers with this version, and that the
// agent answers too.
func panelHealthy(ctx context.Context, cfg config.Config, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addr, err := localAddr(cfg.Listen)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/v1/health", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var h struct {
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
		return fmt.Errorf("health check: %w", err)
	}
	if resp.StatusCode != http.StatusOK || h.Status != "ok" || h.Version != want {
		return fmt.Errorf("health check: status %d, version %q (want %q)", resp.StatusCode, h.Version, want)
	}
	c := agent.Client{SocketPath: cfg.AgentSocket}
	return c.Call(ctx, "system.info", agent.Actor{Username: "self-update"}, nil, nil)
}

// localAddr is where this machine reaches the panel: listening on every
// address (":8443", "0.0.0.0:8443") includes loopback.
func localAddr(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return net.JoinHostPort(host, port), nil
}

// chownLayte gives a file to the panel's system user.
func chownLayte(f *os.File) error {
	u, err := user.Lookup("layte")
	if err != nil {
		return err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	return f.Chown(uid, gid)
}

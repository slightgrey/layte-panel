package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/system"
	"github.com/slightgrey/layte-panel/internal/templates"
)

// Installing an app's packages and building it. This runs code from the
// internet (packages have install scripts), so it gets the same sandbox as
// the app itself, as a temporary systemd service with a RAM limit. Only one
// runs at a time on the server: two builds at once are too much for a small
// server.

const (
	buildUnit = "layte-build.service"
	// AppBuildTimeout is how long installing and building may take together.
	AppBuildTimeout = 20 * time.Minute
	buildReserveMB  = 128 // RAM a build leaves to the rest of the server
	minBuildMB      = 256
	maxBuildMB      = 4096
	deployLog       = "logs/deploy.log"
)

var buildMu sync.Mutex

// build is one run of packages + build script in a site's folder.
type build struct {
	site    templates.Site
	dir     string // the project's folder, relative to the site's
	node    string // version
	limited bool   // in the login's slice
}

// buildMemoryMB: what the server can spare now.
func (d Deps) buildMemoryMB() int {
	avail := 1024
	if b, err := d.FS.ReadFile("/proc/meminfo"); err == nil {
		if n := parseMeminfoKB(string(b))["MemAvailable"]; n > 0 {
			avail = int(n >> 20)
		}
	}
	return min(max(avail-buildReserveMB, minBuildMB), maxBuildMB)
}

// run executes node with args in the project's folder; its output goes to
// logs/deploy.log.
func (d Deps) runBuild(ctx context.Context, b build, env []string, args ...string) (AppResult, error) {
	memory := d.buildMemoryMB()
	a := []string{"--wait", "--pipe", "--collect", "--service-type=exec", "--unit=" + buildUnit,
		"--working-directory=" + b.site.Dir() + "/" + b.dir,
		fmt.Sprintf("--property=MemoryMax=%dM", memory),
		fmt.Sprintf("--property=TasksMax=%d", appTasksMax),
		fmt.Sprintf("--property=RuntimeMaxSec=%d", int(AppBuildTimeout.Seconds())),
		"--property=EnvironmentFile=-" + appEnvPath(b.site.Domain),
		"--nice=10"}
	if b.limited {
		a = append(a, "--slice="+d.acctSlice(b.site.User))
	}
	for _, p := range appSandbox(b.site) {
		a = append(a, "--property="+p)
	}
	for _, e := range append(appEnv(b.site, b.node), env...) {
		a = append(a, "--setenv="+e)
	}
	a = append(a, "--", d.SelfBin, "app-run", b.site.Dir()+"/"+deployLog, nodeBin(b.node))
	res, err := d.Runner.RunCmd(ctx, system.Cmd{Bin: systemdRunBin, Args: append(a, args...)})
	if err == nil {
		return AppResult{OK: true}, nil
	}
	if ctx.Err() != nil {
		// Only systemd-run was stopped; the build itself is systemd's.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		d.Runner.Run(stop, systemctl, "stop", buildUnit)
		return AppResult{}, errors.New("it took too long and was stopped")
	}
	out := AppResult{Reason: "it ended with an error", Output: d.appOutput(ctx, AppRef{b.site.Domain, b.site.User}, deployLog, 25)}
	if strings.Contains(res.Output(), "oom-kill") {
		out.OutOfRAM = true
		out.Reason = fmt.Sprintf("it needed more RAM than the server can spare now (%d MB)", memory)
	} else if len(out.Output) == 0 {
		out.Reason += ": " + failure(res, err, 3)
	}
	return out, nil
}

// AppPackagesParams install the app's packages, and with Build run its
// "build" script after.
type AppPackagesParams struct {
	AppRef
	Node    string `json:"node"`
	Build   bool   `json:"build,omitempty"`
	Limited bool   `json:"limited,omitempty"`
}

func (p AppPackagesParams) Validate() error {
	if err := p.AppRef.Validate(); err != nil {
		return err
	}
	_, err := nodeRelease(p.Node)
	return err
}

func (d Deps) appPackages(ctx context.Context, _ agent.Actor, p AppPackagesParams) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	release, err := nodeRelease(p.Node)
	if err != nil {
		return nil, err
	}
	if !buildMu.TryLock() {
		return nil, agent.Errorf("build_busy", "another build is running on this server; try again when it's done")
	}
	defer buildMu.Unlock()
	if ok, _ := d.FS.Exists(nodeBin(release.Version)); !ok {
		return nil, agent.Errorf(agent.CodeInvalidParams, "Node.js %s isn't installed", release.Version)
	}
	return d.buildProject(ctx, build{site: p.site(), dir: AppDir, node: release.Version, limited: p.Limited}, p.Build)
}

// buildProject installs the packages (exactly the lockfile's, if there is
// one) and runs the build script. Callers hold buildMu.
func (d Deps) buildProject(ctx context.Context, b build, script bool) (AppResult, error) {
	has := func(name string) bool {
		_, err := d.siteFile(ctx, b.site, fileops.Request{Op: "stat", Path: b.dir + "/" + name})
		return err == nil
	}
	if !has("package.json") {
		return AppResult{Reason: "there is no package.json in " + b.dir}, nil
	}
	// A fresh log per build; the app's sandbox recreates it as the site's user.
	d.siteFile(ctx, b.site, fileops.Request{Op: "delete", Path: deployLog})
	defer d.siteFile(context.WithoutCancel(ctx), b.site, fileops.Request{Op: "delete", Path: "tmp/npm"}) // npm's download cache

	install := "install"
	if has("package-lock.json") || has("npm-shrinkwrap.json") {
		install = "ci"
	}
	args := []string{npmCLI(b.node), install, "--no-audit", "--no-fund", "--no-progress"}
	if script {
		args = append(args, "--include=dev") // build tools are usually dev dependencies
	} else {
		args = append(args, "--omit=dev")
	}
	res, err := d.runBuild(ctx, b, nil, args...)
	if err != nil {
		return res, fmt.Errorf("install the packages: %w", err)
	}
	if !res.OK {
		res.Reason = "installing the packages failed: " + res.Reason
		return res, nil
	}
	if script {
		if res, err = d.runBuild(ctx, b, []string{"NODE_ENV=production"}, npmCLI(b.node), "run", "build"); err != nil {
			return res, fmt.Errorf("build: %w", err)
		}
		if !res.OK {
			res.Reason = "the build failed: " + res.Reason
		}
	}
	return res, nil
}

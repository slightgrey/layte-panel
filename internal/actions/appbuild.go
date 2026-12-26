package actions

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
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
	lowBuildMB      = 600 // below it, pnpm gets lighter settings
	deployLog       = "logs/deploy.log"
	buildCache      = "tmp/npm" // the package manager's downloads, deleted after each build
)

var buildMu sync.Mutex

var errBuildBusy = agent.Errorf("build_busy", "another build is running on this server; try again when it's done")

// build is a project whose packages are installed, and that may be built.
type build struct {
	site    templates.Site
	dir     string // the project's folder, relative to the site's
	node    string // version
	limited bool   // in the login's slice
	setup   string // a package.json script to run last ("" = none)
	php     string // Laravel: the site's PHP version, for build tools that call php
}

// serverMemoryMB is the server's RAM: in all, and what programs could still get.
func (d Deps) serverMemoryMB() (total, free int) {
	if b, err := d.FS.ReadFile("/proc/meminfo"); err == nil {
		m := parseMeminfoKB(string(b))
		return int(m["MemTotal"] >> 20), int(m["MemAvailable"] >> 20)
	}
	return 0, 0
}

// spareMemoryMB is what the server can really spare for a build now.
func (d Deps) spareMemoryMB() int {
	_, free := d.serverMemoryMB()
	if free == 0 {
		free = 1024 // unknown
	}
	return min(max(free-buildReserveMB, 0), maxBuildMB)
}

// buildMemoryMB is the RAM limit of a build started now. Below minBuildMB
// nothing would work, so a build gets that much and may fail.
func (d Deps) buildMemoryMB() int { return max(d.spareMemoryMB(), minBuildMB) }

// runBuild runs node with args in the project's folder.
func (d Deps) runBuild(ctx context.Context, b build, env []string, args ...string) (AppResult, error) {
	vars := appEnv(b.site, b.node)
	if b.php != "" {
		for i, v := range vars {
			if p, ok := strings.CutPrefix(v, "PATH="); ok {
				vars[i] = "PATH=" + phpDir(b.php) + ":" + p
			}
		}
	}
	return d.runInSandbox(ctx, sandboxRun{
		site: b.site, unit: buildUnit, dir: b.dir, limited: b.limited, timeout: AppBuildTimeout, memoryMB: d.buildMemoryMB(),
		env: append(vars, env...), props: []string{"EnvironmentFile=-" + appEnvPath(b.site.Domain)},
	}, append([]string{nodeBin(b.node)}, args...)...)
}

// sandboxRun is a program run once for a site, as a temporary systemd
// service with the app's sandbox.
type sandboxRun struct {
	site     templates.Site
	unit     string
	dir      string // working folder, relative to the site's
	limited  bool   // in the login's slice
	timeout  time.Duration
	memoryMB int
	env      []string
	props    []string // more systemd settings
}

// runInSandbox runs a program (an absolute path and its arguments); its
// output goes to logs/deploy.log.
func (d Deps) runInSandbox(ctx context.Context, b sandboxRun, program ...string) (AppResult, error) {
	a := []string{"--wait", "--pipe", "--collect", "--service-type=exec", "--unit=" + b.unit,
		"--working-directory=" + strings.TrimSuffix(b.site.Dir()+"/"+b.dir, "/"),
		fmt.Sprintf("--property=MemoryMax=%dM", b.memoryMB),
		fmt.Sprintf("--property=TasksMax=%d", appTasksMax),
		fmt.Sprintf("--property=RuntimeMaxSec=%d", int(b.timeout.Seconds())),
		"--nice=10"}
	if b.limited {
		a = append(a, "--slice="+d.acctSlice(b.site.User))
	}
	for _, p := range append(appSandbox(b.site), b.props...) {
		a = append(a, "--property="+p)
	}
	for _, e := range b.env {
		a = append(a, "--setenv="+e)
	}
	a = append(a, "--", d.SelfBin, "app-run", b.site.Dir()+"/"+deployLog)
	res, err := d.Runner.RunCmd(ctx, system.Cmd{Bin: systemdRunBin, Args: append(a, program...)})
	if err == nil {
		return AppResult{OK: true}, nil
	}
	if ctx.Err() != nil {
		// Only systemd-run was stopped; the program itself is systemd's.
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		d.Runner.Run(stop, systemctl, "stop", b.unit)
		return AppResult{}, errors.New("it took too long and was stopped")
	}
	out := AppResult{Reason: "it ended with an error", Output: d.appOutput(ctx, AppRef{b.site.Domain, b.site.User}, deployLog, 25)}
	if strings.Contains(res.Output(), "oom-kill") {
		out.OutOfRAM = true
		out.Reason = fmt.Sprintf("it needed more RAM than the server can spare now (%d MB)", b.memoryMB)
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
		return nil, errBuildBusy
	}
	defer buildMu.Unlock()
	if ok, _ := d.FS.Exists(nodeBin(release.Version)); !ok {
		return nil, agent.Errorf(agent.CodeInvalidParams, "Node.js %s isn't installed", release.Version)
	}
	d.siteFile(ctx, p.site(), fileops.Request{Op: "delete", Path: deployLog}) // a fresh log per build
	return d.buildProject(ctx, build{site: p.site(), dir: AppDir, node: release.Version, limited: p.Limited}, p.Build)
}

// packageJSON is the part of a project's package.json Layte looks at.
type packageJSON struct {
	Scripts        map[string]string `json:"scripts"`
	PackageManager string            `json:"packageManager"` // "pnpm@10.1.0+sha512.…"
}

func (d Deps) readPackage(ctx context.Context, site templates.Site, dir string) (p packageJSON) {
	resp, err := d.siteFile(ctx, site, fileops.Request{Op: "read", Path: dir + "/package.json", Length: 1 << 20})
	if err == nil {
		json.Unmarshal(resp.Data, &p) // broken: the package manager will say so
	}
	return p
}

// packageManager is how to run the project's package manager with node.
type packageManager struct {
	run       []string // node's arguments that start it
	install   []string
	dev, prod string // install's option with, and without, development packages ("" = none)
	env       []string
}

var packageManagerRe = regexp.MustCompile(`^(pnpm|yarn)@([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.]+)?)(?:\+|$)`)

// Used when package.json doesn't say which version.
const (
	defaultPNPM      = "10"
	defaultYarn      = "1.22.22"
	defaultYarnBerry = "4"
)

// findPackageManager: pnpm or Yarn if package.json or a lockfile says so,
// else npm. npm comes with Node.js; the others are fetched by npx.
func (d Deps) findPackageManager(ctx context.Context, b build, pkg packageJSON) packageManager {
	// In a monorepo the lockfile is in the repository's top folder.
	dirs := []string{b.dir}
	if parts := strings.Split(b.dir, "/"); parts[0] == releasesDir && len(parts) > 2 {
		dirs = append(dirs, strings.Join(parts[:2], "/"))
	}
	find := func(name string) string {
		for _, dir := range dirs {
			if d.siteFileType(ctx, b.site, dir+"/"+name) == "file" {
				return dir + "/" + name
			}
		}
		return ""
	}
	m := packageManagerRe.FindStringSubmatch(pkg.PackageManager)
	if m == nil && len(dirs) > 1 {
		m = packageManagerRe.FindStringSubmatch(d.readPackage(ctx, b.site, dirs[1]).PackageManager)
	}
	name, version := "", ""
	if m != nil {
		name, version = m[1], m[2]
	}
	npx := func(pkg string) []string {
		return []string{strings.TrimSuffix(npmCLI(b.node), "npm-cli.js") + "npx-cli.js", "--yes", pkg}
	}
	cache := b.site.Dir() + "/" + buildCache

	pnpmLock, yarnLock := find("pnpm-lock.yaml"), find("yarn.lock")
	switch {
	case name == "pnpm" || name == "" && pnpmLock != "":
		pm := packageManager{run: npx("pnpm@" + cmp.Or(version, defaultPNPM)), install: []string{"install", "--store-dir=" + cache + "/pnpm"}, dev: "--no-prod", prod: "--prod"}
		if d.buildMemoryMB() < lowBuildMB {
			// Fewer things at once: slower, but it fits in 256 MB.
			pm.env = []string{"PNPM_MAX_WORKERS=1"}
			pm.install = append(pm.install, "--network-concurrency=4", "--child-concurrency=1")
		}
		if pnpmLock != "" {
			pm.install = append(pm.install, "--frozen-lockfile")
		}
		return pm
	case name == "yarn" || yarnLock != "":
		if version == "" {
			version = defaultYarn
			if resp, err := d.siteFile(ctx, b.site, fileops.Request{Op: "read", Path: yarnLock, Length: 4 << 10}); err == nil && strings.Contains(string(resp.Data), "__metadata:") {
				version = defaultYarnBerry
			}
		}
		if strings.HasPrefix(version, "1.") {
			pm := packageManager{run: npx("yarn@" + version), install: []string{"install", "--non-interactive"}, dev: "--production=false", prod: "--production=true",
				env: []string{"YARN_CACHE_FOLDER=" + cache + "/yarn"}}
			if yarnLock != "" {
				pm.install = append(pm.install, "--frozen-lockfile")
			}
			return pm
		}
		// Newer Yarn installs everything; node needs a real node_modules.
		pm := packageManager{run: npx("@yarnpkg/cli-dist@" + version), install: []string{"install"},
			env: []string{"YARN_NODE_LINKER=node-modules", "YARN_GLOBAL_FOLDER=" + cache + "/yarn", "YARN_ENABLE_TELEMETRY=0"}}
		if yarnLock != "" {
			pm.install = append(pm.install, "--immutable")
		}
		return pm
	}
	install := "install"
	for _, lock := range []string{"package-lock.json", "npm-shrinkwrap.json"} {
		if d.siteFileType(ctx, b.site, b.dir+"/"+lock) == "file" {
			install = "ci"
		}
	}
	return packageManager{run: []string{npmCLI(b.node)}, install: []string{install, "--no-audit", "--no-fund", "--no-progress"}, dev: "--include=dev", prod: "--omit=dev"}
}

// buildProject installs the packages (exactly the lockfile's, if there is
// one), runs the build script if asked, and then the setup script. Callers
// hold buildMu.
func (d Deps) buildProject(ctx context.Context, b build, script bool) (AppResult, error) {
	if d.siteFileType(ctx, b.site, b.dir+"/package.json") != "file" {
		return AppResult{Reason: "there is no package.json in " + b.dir}, nil
	}
	defer d.siteFile(context.WithoutCancel(ctx), b.site, fileops.Request{Op: "delete", Path: buildCache})

	pm := d.findPackageManager(ctx, b, d.readPackage(ctx, b.site, b.dir))
	args := append(slices.Clone(pm.run), pm.install...)
	mode := pm.prod
	if script {
		mode = pm.dev // build tools are usually development packages
	}
	if mode != "" {
		args = append(args, mode)
	}
	res, err := d.runBuild(ctx, b, pm.env, args...)
	if err != nil {
		return res, fmt.Errorf("install the packages: %w", err)
	}
	if !res.OK {
		res.Reason = "installing the packages failed: " + res.Reason
		return res, nil
	}
	run := func(name, failed string) error {
		if res, err = d.runBuild(ctx, b, append([]string{"NODE_ENV=production"}, pm.env...), append(slices.Clone(pm.run), "run", name)...); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if !res.OK {
			res.Reason = failed + ": " + res.Reason
		}
		return nil
	}
	if script {
		if err := run("build", "the build failed"); err != nil || !res.OK {
			return res, err
		}
	}
	if b.setup != "" {
		if err := run(b.setup, "the setup script failed"); err != nil {
			return res, err
		}
	}
	return res, nil
}

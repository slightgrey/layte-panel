package actions

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/system"
	"github.com/slightgrey/layte-panel/internal/templates"
	"github.com/slightgrey/layte-panel/internal/validate"
)

// Node.js apps. Each one is a systemd service of its own,
// layte-app-<domain>.service:
//
//   - it runs as the site's user, in a sandbox that shows it only its own
//     site folder, with a RAM limit (inside its site login's slice, if any);
//   - it listens on 127.0.0.1, on the port Layte gave it; nginx passes
//     visitors on to it;
//   - it is started by `layte app-run`, which opens the app's log file as
//     the site's user. (systemd would open it as root, and a user who swaps
//     the file for a symlink could then write anywhere.)

const (
	appUnitPrefix = "layte-app-"
	appEnvDir     = "/etc/layte/node" // <domain>.env: the app's variables, root only
	logrotateDir  = "/etc/logrotate.d"
	appTasksMax   = 256
	// AppDir is the app's folder in the site's folder.
	AppDir = "app"
	// AppStartWait is how long a started app may take to answer.
	AppStartWait = time.Minute
	minAppMemory = 128
	maxAppMemory = 16384
)

func appUnit(domain string) string      { return appUnitPrefix + domain + ".service" }
func appUnitPath(domain string) string  { return systemdUnitDir + "/" + appUnit(domain) }
func appEnvPath(domain string) string   { return appEnvDir + "/" + domain + ".env" }
func appLogrotate(domain string) string { return logrotateDir + "/" + appUnitPrefix + domain }

func validAppPort(p int) error {
	if p < templates.MinAppPort || p > templates.MaxAppPort {
		return fmt.Errorf("port %d is not an app port", p)
	}
	return nil
}

var (
	npmScriptRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.-]{0,63}$`)
	startFileRe = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_./-]{0,199}\.(js|mjs|cjs)$`)
)

// StartArgs are node's arguments for a start command: a file in the app
// ("server.js", "dist/main.mjs") or a script of its package.json ("start").
// It is never passed to a shell.
func StartArgs(start string) ([]string, error) {
	if strings.HasSuffix(start, ".js") || strings.HasSuffix(start, ".mjs") || strings.HasSuffix(start, ".cjs") {
		if !startFileRe.MatchString(start) || path.Clean(start) != start || slices.Contains(strings.Split(start, "/"), "..") {
			return nil, fmt.Errorf("%q isn't a file name Layte Panel can start (like server.js or dist/main.js)", start)
		}
		return []string{start}, nil
	}
	if !npmScriptRe.MatchString(start) {
		return nil, errors.New("the start command is a script name from package.json (like start) or a .js, .mjs or .cjs file")
	}
	// node --run is npm run without npm staying in memory next to the app.
	return []string{"--run", start}, nil
}

// AppRef names a Node.js site.
type AppRef struct {
	Domain   string `json:"domain"`
	Username string `json:"username"`
}

func (p AppRef) Validate() error {
	return DirsParams{Username: p.Username, Domain: p.Domain}.Validate()
}

func (p AppRef) site() templates.Site { return templates.Site{Domain: p.Domain, User: p.Username} }

// AppParams describe the app's service.
type AppParams struct {
	AppRef
	Node     string `json:"node"`  // "24"
	Start    string `json:"start"` // see StartArgs
	Port     int    `json:"port"`
	MemoryMB int    `json:"memory_mb"`
	// Limited: inside the site login's limits (its slice).
	Limited bool `json:"limited,omitempty"`
	// Dir is the deployed version to run (see ReleaseDir), "" = uploaded files.
	Dir string `json:"dir,omitempty"`
	// Starter puts a small example app in place if there is none yet.
	Starter bool `json:"starter,omitempty"`
}

// ValidateApp checks the settings a user may choose.
func ValidateApp(node, start string, memoryMB int) error {
	if _, err := nodeRelease(node); err != nil {
		return err
	}
	if _, err := StartArgs(start); err != nil {
		return err
	}
	if memoryMB < minAppMemory || memoryMB > maxAppMemory {
		return fmt.Errorf("the app's memory limit must be %d-%d MB", minAppMemory, maxAppMemory)
	}
	return nil
}

func (p AppParams) Validate() error {
	if err := p.AppRef.Validate(); err != nil {
		return err
	}
	if err := validAppPort(p.Port); err != nil {
		return err
	}
	if p.Dir != "" {
		if err := validReleaseDir(p.Dir); err != nil {
			return err
		}
	}
	return ValidateApp(p.Node, p.Start, p.MemoryMB)
}

// appSandbox are the systemd settings that lock the app (and its builds)
// in: no new privileges, a read-only system, and no home folder except the
// site's own.
func appSandbox(site templates.Site) []string {
	return []string{
		"User=" + site.User,
		"Group=" + site.User,
		"UMask=0027",
		"NoNewPrivileges=yes",
		"CapabilityBoundingSet=",
		"ProtectSystem=strict",
		"ProtectHome=tmpfs",
		"BindPaths=" + site.Dir(),
		"PrivateTmp=yes",
		"PrivateDevices=yes",
		"ProtectProc=invisible",
		"ProtectClock=yes",
		"ProtectControlGroups=yes",
		"ProtectHostname=yes",
		"ProtectKernelLogs=yes",
		"ProtectKernelModules=yes",
		"ProtectKernelTunables=yes",
		"RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK",
		"RestrictNamespaces=yes",
		"RestrictRealtime=yes",
		"RestrictSUIDSGID=yes",
		"LockPersonality=yes",
		"SystemCallArchitectures=native",
		// Not MemoryDenyWriteExecute: Node.js compiles JavaScript while it runs.
	}
}

// appEnv are the variables Layte sets for everything it runs in the app.
func appEnv(site templates.Site, nodeVersion string) []string {
	return []string{
		"HOME=" + site.Dir(),
		"TMPDIR=" + site.Dir() + "/tmp",
		"PATH=" + nodeDir(nodeVersion) + "/bin:/usr/local/bin:/usr/bin:/bin",
		"npm_config_cache=" + site.Dir() + "/tmp/npm",
		"npm_config_update_notifier=false",
		"NEXT_TELEMETRY_DISABLED=1",
	}
}

func (d Deps) appUnitContent(p AppParams, version, slice string) (string, error) {
	args, err := StartArgs(p.Start)
	if err != nil {
		return "", err
	}
	site := p.site()
	var b strings.Builder
	fmt.Fprintf(&b, `%s — do not edit by hand
[Unit]
Description=Node.js app of %s (Layte Panel)
After=network.target
StartLimitIntervalSec=120
StartLimitBurst=5

[Service]
Type=exec
WorkingDirectory=%s/%s
ExecStart=%s app-run %s/logs/app.log %s %s
Restart=on-failure
RestartSec=3
`, system.Marker, p.Domain, site.Dir(), cmp.Or(p.Dir, AppDir), d.SelfBin, site.Dir(), nodeBin(version), strings.Join(args, " "))
	if slice != "" {
		b.WriteString("Slice=" + slice + "\n")
	}
	fmt.Fprintf(&b, "MemoryMax=%dM\nMemorySwapMax=0\nTasksMax=%d\n", p.MemoryMB, appTasksMax)
	for _, e := range append(appEnv(site, version), "NODE_ENV=production", "PORT="+strconv.Itoa(p.Port), "HOST=127.0.0.1", "HOSTNAME=127.0.0.1") {
		b.WriteString("Environment=" + e + "\n")
	}
	b.WriteString("# The app's own variables (root only; systemd reads them before it drops root).\n")
	b.WriteString("EnvironmentFile=-" + appEnvPath(p.Domain) + "\n")
	b.WriteString(strings.Join(appSandbox(site), "\n") + "\n\n[Install]\nWantedBy=multi-user.target\n")
	return b.String(), nil
}

func appLogrotateContent(site templates.Site) string {
	return fmt.Sprintf(`%s — do not edit by hand
%s/logs/app.log %s/logs/deploy.log {
	su %s %s
	weekly
	maxsize 10M
	rotate 3
	compress
	copytruncate
	missingok
	notifempty
}
`, system.Marker, site.Dir(), site.Dir(), site.User, site.User)
}

// starterApp is what a new Node.js site runs until its own code arrives.
func starterApp(domain string) map[string]string {
	return map[string]string{
		"package.json": fmt.Sprintf(`{
  "name": "%s",
  "private": true,
  "type": "module",
  "scripts": {
    "start": "node server.js"
  }
}
`, domain),
		"server.js": fmt.Sprintf(`// A small example app. Replace the files in this folder with your own.
import { createServer } from "node:http";

const page = "<!doctype html><title>%[1]s</title><h1>%[1]s is ready</h1><p>Upload your Node.js app to replace this page.</p>";

// Layte Panel tells the app its port in PORT; listen on 127.0.0.1 only.
createServer((req, res) => {
  res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" });
  res.end(page);
}).listen(process.env.PORT, "127.0.0.1", () => console.log("Listening on port " + process.env.PORT));
`, domain),
	}
}

// siteFile runs a file operation in the site's folder as its user.
func (d Deps) siteFile(ctx context.Context, site templates.Site, req fileops.Request) (fileops.Response, error) {
	cred, err := d.Users.Lookup(site.User)
	if err != nil {
		return fileops.Response{}, err
	}
	req.Root = site.Dir()
	resp, err := d.FileOps.Run(ctx, cred, req)
	if err == nil && resp.Error != "" {
		err = agent.Errorf("fs_error", "%s %s: %s", req.Op, req.Path, resp.Error)
	}
	return resp, err
}

// appWrite installs Node.js if needed and writes the app's service (and its
// log rotation). It doesn't start it: app.control does.
func (d Deps) appWrite(ctx context.Context, _ agent.Actor, p AppParams) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	release, err := nodeRelease(p.Node)
	if err != nil {
		return nil, err
	}
	nodeMu.Lock()
	defer nodeMu.Unlock()
	if err := d.Node.Ensure(ctx, release); err != nil {
		return nil, err
	}
	if p.Starter {
		if _, err := d.siteFile(ctx, p.site(), fileops.Request{Op: "stat", Path: AppDir}); err != nil {
			if _, err := d.siteFile(ctx, p.site(), fileops.Request{Op: "mkdir", Path: AppDir}); err != nil {
				return nil, err
			}
			for name, body := range starterApp(p.Domain) {
				if _, err := d.siteFile(ctx, p.site(), fileops.Request{Op: "write", Path: AppDir + "/" + name, Chunk: []byte(body), Final: true}); err != nil {
					return nil, err
				}
			}
		}
	}
	slice := ""
	if p.Limited {
		slice = d.acctSlice(p.Username)
		if ok, _ := d.FS.Exists(systemdUnitDir + "/" + slice); !ok {
			if _, err := d.accountApply(ctx, agent.Actor{}, AccountParams{Username: p.Username}); err != nil {
				return nil, err
			}
		}
	}
	unit, err := d.appUnitContent(p, release.Version, slice)
	if err != nil {
		return nil, err
	}
	if err := d.FS.MkdirAll(systemdUnitDir, 0o755); err != nil {
		return nil, err
	}
	if err := system.WriteConfig(ctx, d.FS, d.Runner, system.WriteSpec{
		Path: appUnitPath(p.Domain), Content: []byte(unit), Reload: daemonReload,
	}); err != nil {
		return nil, configError(err)
	}
	if ok, _ := d.FS.Exists(logrotateDir); ok {
		if err := system.WriteConfig(ctx, d.FS, d.Runner, system.WriteSpec{
			Path: appLogrotate(p.Domain), Content: []byte(appLogrotateContent(p.site())),
		}); err != nil {
			return nil, err
		}
	}
	d.pruneNode()
	return map[string]string{"unit": appUnit(p.Domain), "node_version": release.Version}, nil
}

// appRemove stops the app and removes its service, variables and log
// rotation (its files stay). Nothing to do is fine.
func (d Deps) appRemove(ctx context.Context, _ agent.Actor, p AppRef) (any, error) {
	nodeMu.Lock()
	defer nodeMu.Unlock()
	removed := false
	if ok, _ := d.FS.Exists(appUnitPath(p.Domain)); ok {
		if res, err := d.Runner.Run(ctx, systemctl, "disable", "--now", appUnit(p.Domain)); err != nil {
			return nil, fmt.Errorf("stop the app: %s", failure(res, err, 3))
		}
		if err := system.RemoveConfig(ctx, d.FS, d.Runner, system.RemoveSpec{Path: appUnitPath(p.Domain), Test: daemonReload, Reload: daemonReload}); err != nil {
			return nil, err
		}
		d.Runner.Run(ctx, systemctl, "reset-failed", appUnit(p.Domain)) // forget a crashed one
		removed = true
	}
	if err := system.RemoveConfig(ctx, d.FS, d.Runner, system.RemoveSpec{Path: appLogrotate(p.Domain)}); err != nil {
		return nil, err
	}
	for _, f := range []string{appEnvPath(p.Domain), deployKeyPath(p.Domain), deployKeyPath(p.Domain) + ".pub"} {
		if ok, _ := d.FS.Exists(f); ok {
			if err := d.FS.Remove(f); err != nil {
				return nil, err
			}
		}
	}
	d.pruneNode()
	return map[string]bool{"removed": removed}, nil
}

// AppStatus is what the App tab shows.
type AppStatus struct {
	// State is systemd's: active, activating (starting, or waiting to try
	// again after a crash), failed, inactive; "" = no service.
	State string `json:"state"`
	// Enabled: it starts with the server (off after Stop).
	Enabled bool `json:"enabled"`
	// Result says how it ended last: success, exit-code, signal, oom-kill, …
	Result      string     `json:"result,omitempty"`
	ExitStatus  int        `json:"exit_status,omitempty"`
	Restarts    int        `json:"restarts"`
	Since       *time.Time `json:"since,omitempty"`
	MemoryBytes int64      `json:"memory_bytes"`
	// NodeVersion is what the service runs; NodeLatest what Layte offers for
	// that line now.
	NodeVersion string `json:"node_version"`
	NodeLatest  string `json:"node_latest"`
	// HTTPStatus is its answer to GET / (0 = no answer).
	HTTPStatus int `json:"http_status"`
	// Exposed: it listens on every address of the server, not just 127.0.0.1.
	Exposed bool `json:"exposed"`
	// Variables are the names of the app's variables, never the values.
	Variables []string `json:"variables"`
	// DeployKey is the site's public deploy key ("" = not made yet).
	DeployKey string `json:"deploy_key,omitempty"`
	// BuildMemoryMB is the RAM the server can spare for a build now;
	// TotalMemoryMB and FreeMemoryMB are the server's.
	BuildMemoryMB int `json:"build_memory_mb"`
	TotalMemoryMB int `json:"total_memory_mb"`
	FreeMemoryMB  int `json:"free_memory_mb"`
	// PlanMemoryMB is the RAM limit of the site's login, which its builds
	// share with its sites (0 = no limit). serve fills it in.
	PlanMemoryMB int `json:"plan_memory_mb,omitempty"`
}

// AppStatusParams: Port as in AppParams; app.status takes 0 for a static
// site, which has no service.
type AppStatusParams struct {
	AppRef
	Port int `json:"port"`
}

func (p AppStatusParams) Validate() error {
	if err := p.AppRef.Validate(); err != nil || p.Port == 0 {
		return err
	}
	return validAppPort(p.Port)
}

var unitNodeRe = regexp.MustCompile(regexp.QuoteMeta(nodeRoot) + `/([0-9]+)\.([0-9]+\.[0-9]+)/bin/node `)

// appState asks systemd about the app's service.
func (d Deps) appState(ctx context.Context, domain string) (AppStatus, error) {
	res, err := d.Runner.Run(ctx, systemctl, "show", "--no-pager",
		"--property=LoadState,ActiveState,UnitFileState,Result,ExecMainStatus,NRestarts,MemoryCurrent,ActiveEnterTimestamp", appUnit(domain))
	if err != nil {
		return AppStatus{}, fmt.Errorf("systemctl show: %s", failure(res, err, 2))
	}
	kv := parseKeyValues(strings.ReplaceAll(string(res.Stdout), "\r\n", "\n"))
	st := AppStatus{Variables: []string{}}
	if kv["LoadState"] == "not-found" {
		return st, nil
	}
	st.State, st.Enabled, st.Result = kv["ActiveState"], kv["UnitFileState"] == "enabled", kv["Result"]
	st.ExitStatus, _ = strconv.Atoi(kv["ExecMainStatus"])
	st.Restarts, _ = strconv.Atoi(kv["NRestarts"])
	if n, err := strconv.ParseInt(kv["MemoryCurrent"], 10, 64); err == nil && n > 0 && n < 1<<50 {
		st.MemoryBytes = n
	}
	if t, err := time.Parse("Mon 2006-01-02 15:04:05 MST", kv["ActiveEnterTimestamp"]); err == nil && st.State == "active" {
		st.Since = &t
	}
	return st, nil
}

func (d Deps) appStatus(ctx context.Context, _ agent.Actor, p AppStatusParams) (any, error) {
	st, err := d.appState(ctx, p.Domain)
	if err != nil {
		return nil, err
	}
	if unit, err := d.FS.ReadFile(appUnitPath(p.Domain)); err == nil {
		if m := unitNodeRe.FindStringSubmatch(string(unit)); m != nil {
			st.NodeVersion = m[1] + "." + m[2]
			if r, err := nodeRelease(m[1]); err == nil {
				st.NodeLatest = r.Version
			}
		}
	}
	vars, err := d.appVars(p.Domain)
	if err != nil {
		return nil, err
	}
	for name := range vars {
		st.Variables = append(st.Variables, name)
	}
	slices.Sort(st.Variables)
	st.DeployKey, st.BuildMemoryMB = d.publicDeployKey(p.Domain), d.spareMemoryMB()
	st.TotalMemoryMB, st.FreeMemoryMB = d.serverMemoryMB()
	if st.State == "active" {
		st.HTTPStatus, _ = d.appAnswers(ctx, p.Domain, p.Port)
		st.Exposed = d.listensEverywhere(p.Port)
	}
	return st, nil
}

// appAnswers asks the app for its home page and returns the HTTP status.
func (d Deps) appAnswers(ctx context.Context, domain string, port int) (int, error) {
	if d.AppCheck != nil {
		return d.AppCheck(ctx, domain, port)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		return 0, err
	}
	req.Host = domain
	req.Header.Set("X-Forwarded-Host", domain)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// listeningPorts reads the TCP ports programs on this server listen on, and
// whether each is open on every address (0.0.0.0 or ::).
func (d Deps) listeningPorts() map[int]bool {
	out := map[int]bool{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, err := d.FS.ReadFile(f)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			// "0: 0100007F:5208 00000000:0000 0A …": local address, remote, state (0A = listening).
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[3] != "0A" {
				continue
			}
			addr, hexPort, ok := strings.Cut(fields[1], ":")
			if !ok {
				continue
			}
			if port, err := strconv.ParseUint(hexPort, 16, 16); err == nil {
				out[int(port)] = out[int(port)] || strings.Trim(addr, "0") == ""
			}
		}
	}
	return out
}

func (d Deps) listensEverywhere(port int) bool { return d.listeningPorts()[port] }

// AppControlParams start, stop or restart the app.
type AppControlParams struct {
	AppStatusParams
	Op string `json:"op"` // start | stop | restart
}

func (p AppControlParams) Validate() error {
	if !slices.Contains([]string{"start", "stop", "restart"}, p.Op) {
		return fmt.Errorf("unknown operation %q", p.Op)
	}
	return errors.Join(validAppPort(p.Port), p.AppStatusParams.Validate())
}

// AppResult says how a start or a build went. A failure of the app itself
// isn't an agent error: Output (the end of its log) must not reach the audit
// log.
type AppResult struct {
	OK         bool     `json:"ok"`
	Reason     string   `json:"reason,omitempty"`
	Output     []string `json:"output,omitempty"` // the app's variables are masked
	HTTPStatus int      `json:"http_status,omitempty"`
	Exposed    bool     `json:"exposed,omitempty"`
	OutOfRAM   bool     `json:"out_of_ram,omitempty"`
	Commit     string   `json:"commit,omitempty"` // deploy.fetch
	Folder     string   `json:"folder,omitempty"` // deploy.build: a static site's finished files
	Notes      []string `json:"notes,omitempty"`  // laravel.deploy: what the user should know
}

func (d Deps) appControl(ctx context.Context, _ agent.Actor, p AppControlParams) (any, error) {
	unit := appUnit(p.Domain)
	if ok, _ := d.FS.Exists(appUnitPath(p.Domain)); !ok {
		return nil, agent.Errorf(agent.CodeNotFound, "%s has no app service", p.Domain)
	}
	if p.Op == "stop" { // stays off, also after a reboot
		if res, err := d.Runner.Run(ctx, systemctl, "disable", "--now", unit); err != nil {
			return nil, fmt.Errorf("stop %s: %s", unit, failure(res, err, 3))
		}
		return AppResult{OK: true}, nil
	}
	return d.startApp(ctx, p.AppStatusParams)
}

// startApp (re)starts the app and waits until it answers.
func (d Deps) startApp(ctx context.Context, p AppStatusParams) (AppResult, error) {
	unit := appUnit(p.Domain)
	if res, err := d.Runner.Run(ctx, systemctl, "enable", unit); err != nil {
		return AppResult{}, fmt.Errorf("enable %s: %s", unit, failure(res, err, 3))
	}
	d.Runner.Run(ctx, systemctl, "reset-failed", unit) // after too many crashes, systemd refuses a start
	if res, err := d.Runner.Run(ctx, systemctl, "restart", unit); err != nil {
		return d.appFailed(ctx, p, "the app couldn't be started: "+failure(res, err, 3), false), nil
	}
	deadline := time.Now().Add(AppStartWait)
	for {
		if status, err := d.appAnswers(ctx, p.Domain, p.Port); err == nil {
			return AppResult{OK: true, HTTPStatus: status, Exposed: d.listensEverywhere(p.Port)}, nil
		}
		st, err := d.appState(ctx, p.Domain)
		if err != nil {
			return AppResult{}, err
		}
		switch {
		case st.Result == "oom-kill":
			return d.appFailed(ctx, p, "the app used more RAM than its limit allows", true), nil
		case st.State == "failed" || st.State == "inactive" || st.Restarts > 0 || st.State == "activating" && st.Result != "success":
			return d.appFailed(ctx, p, fmt.Sprintf("the app stopped right after it started (exit code %d)", st.ExitStatus), false), nil
		case time.Now().After(deadline):
			return d.appFailed(ctx, p, fmt.Sprintf("the app runs, but doesn't answer on port %d; it must listen on the port in the PORT variable", p.Port), false), nil
		}
		select {
		case <-ctx.Done():
			return AppResult{}, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (d Deps) appFailed(ctx context.Context, p AppStatusParams, reason string, oom bool) AppResult {
	return AppResult{Reason: reason, OutOfRAM: oom, Output: d.appOutput(ctx, p.AppRef, "logs/app.log", 15)}
}

// appOutput is the end of one of the app's logs, with its variables' values
// masked. It's read as the site's user: the file is theirs.
func (d Deps) appOutput(ctx context.Context, p AppRef, file string, lines int) []string {
	const tail = 16 << 10
	st, err := d.siteFile(ctx, p.site(), fileops.Request{Op: "stat", Path: file})
	if err != nil {
		return nil
	}
	resp, err := d.siteFile(ctx, p.site(), fileops.Request{Op: "read", Path: file, Offset: max(0, st.Size-tail), Length: tail})
	if err != nil {
		return nil
	}
	text := strings.ToValidUTF8(string(resp.Data), "")
	vars, _ := d.appVars(p.Domain)
	for _, v := range vars {
		if len(v) >= 4 {
			text = strings.ReplaceAll(text, v, "***")
		}
	}
	var out []string
	for _, l := range strings.Split(ansiRe.ReplaceAllString(text, ""), "\n") {
		if l = strings.TrimRight(l, " \r\t"); l != "" {
			if r := []rune(l); len(r) > 300 {
				l = string(r[:300]) + "…"
			}
			out = append(out, l)
		}
	}
	return out[max(0, len(out)-lines):]
}

// ansiRe matches terminal colour codes.
var ansiRe = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// Variables.

const (
	maxAppVars    = 100
	maxAppVarSize = 8 << 10
)

var (
	envNameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)
	// reservedVars are the ones Layte sets: changing them breaks the app.
	reservedVars = []string{"PORT", "HOST", "HOSTNAME", "HOME", "PATH", "TMPDIR"}
)

// AppEnvParams change the app's variables. The field's name keeps it out of
// the audit log ("secret" is always redacted).
type AppEnvParams struct {
	AppRef
	SecretVars map[string]string `json:"secret_vars,omitempty"` // name → value, added or replaced
	Remove     []string          `json:"remove,omitempty"`
}

// ValidateAppVars checks names and values. Errors never contain a value.
func ValidateAppVars(set map[string]string, remove []string) error {
	if len(set) > maxAppVars || len(remove) > maxAppVars {
		return fmt.Errorf("at most %d variables", maxAppVars)
	}
	total := 0
	for name, v := range set {
		if !envNameRe.MatchString(name) {
			return errors.New("variable names use letters, digits and _, and don't start with a digit")
		}
		if slices.Contains(reservedVars, name) {
			return fmt.Errorf("%s is set by Layte Panel", name)
		}
		if len(v) > maxAppVarSize || !validate.PrintableLine(v) {
			return fmt.Errorf("%s: a value is one line of text, at most 8 KB", name)
		}
		total += len(name) + len(v)
	}
	if total > 128<<10 {
		return errors.New("the variables are too large together")
	}
	for _, name := range remove {
		if !envNameRe.MatchString(name) {
			return errors.New("invalid variable name")
		}
	}
	return nil
}

func (p AppEnvParams) Validate() error {
	if err := p.AppRef.Validate(); err != nil {
		return err
	}
	return ValidateAppVars(p.SecretVars, p.Remove)
}

// appVars reads the app's variables file (nil if there is none).
func (d Deps) appVars(domain string) (map[string]string, error) {
	if ok, _ := d.FS.Exists(appEnvPath(domain)); !ok {
		return nil, nil
	}
	b, err := d.FS.ReadFile(appEnvPath(domain))
	if err != nil {
		return nil, fmt.Errorf("read the app's variables: %w", err)
	}
	return parseAppVars(string(b)), nil
}

// The file is a systemd EnvironmentFile: NAME="value" lines, where \ " $ and
// ` in a value are written with a \ before them.
var (
	envQuote   = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")
	envUnquote = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`, "\\`", "`")
)

func formatAppVars(vars map[string]string) []byte {
	names := make([]string, 0, len(vars))
	for n := range vars {
		names = append(names, n)
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString(system.Marker + " — change them on the site's App tab\n")
	for _, n := range names {
		b.WriteString(n + `="` + envQuote.Replace(vars[n]) + "\"\n")
	}
	return []byte(b.String())
}

func parseAppVars(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		name, v, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") || len(v) < 2 {
			continue
		}
		out[name] = envUnquote.Replace(v[1 : len(v)-1])
	}
	return out
}

// appEnvSet changes the app's variables. The app sees them after a restart.
func (d Deps) appEnvSet(ctx context.Context, _ agent.Actor, p AppEnvParams) (any, error) {
	if err := d.requireSiteUser(p.Username); err != nil {
		return nil, err
	}
	vars, err := d.appVars(p.Domain)
	if err != nil {
		return nil, err
	}
	if vars == nil {
		vars = map[string]string{}
	}
	for _, n := range p.Remove {
		delete(vars, n)
	}
	for n, v := range p.SecretVars {
		vars[n] = v
	}
	if len(vars) > maxAppVars {
		return nil, agent.Errorf(agent.CodeInvalidParams, "at most %d variables", maxAppVars)
	}
	if err := d.FS.MkdirAll(appEnvDir, 0o700); err != nil {
		return nil, err
	}
	if err := d.FS.WriteFileAtomic(appEnvPath(p.Domain), formatAppVars(vars), 0o600); err != nil {
		return nil, errors.New("the app's variables couldn't be saved")
	}
	return map[string]int{"variables": len(vars)}, nil
}

// NodeInfo is what Layte offers for Node.js sites.
type NodeInfo struct {
	Versions []NodeVersion `json:"versions"`
	// UsedPorts are the app ports something on the server listens on.
	UsedPorts []int `json:"used_ports"`
}

type NodeVersion struct {
	Major     string `json:"major"`
	Version   string `json:"version"`
	EOL       string `json:"eol"`
	Installed bool   `json:"installed"`
}

func (d Deps) nodeInfo(_ context.Context, _ agent.Actor, _ agent.NoParams) (any, error) {
	info := NodeInfo{Versions: []NodeVersion{}, UsedPorts: []int{}}
	for _, r := range nodeReleases {
		ok, _ := d.FS.Exists(nodeBin(r.Version))
		info.Versions = append(info.Versions, NodeVersion{Major: r.Major, Version: r.Version, EOL: r.EOL, Installed: ok})
	}
	for p := range d.listeningPorts() {
		if validAppPort(p) == nil {
			info.UsedPorts = append(info.UsedPorts, p)
		}
	}
	slices.Sort(info.UsedPorts)
	return info, nil
}

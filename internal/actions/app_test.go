package actions

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/system"
)

func TestStartArgs(t *testing.T) {
	for start, want := range map[string]string{
		"start": "--run start", "start:prod": "--run start:prod", "server.js": "server.js",
		"dist/main.mjs": "dist/main.mjs", ".output/server/index.mjs": ".output/server/index.mjs",
	} {
		got, err := StartArgs(start)
		if err != nil || strings.Join(got, " ") != want {
			t.Errorf("%q: %v %v", start, got, err)
		}
	}
	for _, bad := range []string{"", "-e", "--inspect", "start; reboot", "a b", "$(id)", "../x.js", "a/../../x.js", "/etc/x.js", "a//b.js", "x.js\nUser=root", "%h.js", "-x.js", "start\n", "..js/../x.js", "./x.js"} {
		if _, err := StartArgs(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAppVars(t *testing.T) {
	vars := map[string]string{"A": "plain", "B": `quo"te \ back\\slash $HOME ` + "`id`", "C": "", "D_1": "ünï code = yes # no", "E": `ends with \`, "F": `\"`}
	if got := parseAppVars(string(formatAppVars(vars))); !maps.Equal(got, vars) {
		t.Errorf("round trip: %q", got)
	}
	for name, v := range map[string]string{"1A": "x", "A-B": "x", "A B": "x", "PORT": "1", "PATH": "/x", "A": "two\nlines", "B": "nul\x00", "C": "\xff", "D": strings.Repeat("x", maxAppVarSize+1)} {
		err := ValidateAppVars(map[string]string{name: v}, nil)
		if err == nil {
			t.Errorf("%s=%.20q accepted", name, v)
		} else if len(v) > 5 && strings.Contains(err.Error(), v) {
			t.Errorf("the error shows the value: %v", err)
		}
	}
	// The audit log must never see the values.
	raw := `{"domain":"a.test","username":"atest","secret_vars":{"API":"hunter2"}}`
	if s := agent.RedactJSON([]byte(raw)); strings.Contains(s, "hunter2") {
		t.Errorf("audit: %s", s)
	}
}

// newAppSite makes a site user and folder for app tests.
func newAppSite(t *testing.T, d Deps) AppParams {
	t.Helper()
	p := AppParams{AppRef: AppRef{Domain: "app.test", Username: "apptest"}, Node: "24", Start: "start", Port: 21000, MemoryMB: 512, Starter: true}
	if _, err := d.siteUserCreate(ctx, agent.Actor{}, UserParams{Username: p.Username}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.siteDirsCreate(ctx, agent.Actor{}, DirsParams{Username: p.Username, Domain: p.Domain}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAppService(t *testing.T) {
	d := devDeps(t)
	p := newAppSite(t, d)
	d.FS.MkdirAll(logrotateDir, 0o755)
	if _, err := d.appWrite(ctx, agent.Actor{}, p); err != nil {
		t.Fatal(err)
	}
	b, err := d.FS.ReadFile(appUnitPath(p.Domain))
	if err != nil {
		t.Fatal(err)
	}
	unit := string(b)
	for _, want := range []string{
		"\nUser=apptest\n", "\nNoNewPrivileges=yes\n", "\nProtectSystem=strict\n", "\nProtectHome=tmpfs\n",
		"\nBindPaths=/home/apptest/app.test\n", "\nMemoryMax=512M\n", "\nEnvironment=PORT=21000\n", "\nEnvironment=HOST=127.0.0.1\n",
		"\nEnvironmentFile=-/etc/layte/node/app.test.env\n", "\nRestart=on-failure\n",
		"\nExecStart=/usr/local/bin/layte app-run /home/apptest/app.test/logs/app.log /usr/local/lib/layte/node/24.24.0/bin/node --run start\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	if strings.Contains(unit, "Slice=") {
		t.Error("in a slice without a site login")
	}
	if ok, _ := d.FS.Exists("/home/apptest/app.test/app/server.js"); !ok {
		t.Error("no starter app")
	}

	// In a login's limits.
	p.Limited = true
	if _, err := d.appWrite(ctx, agent.Actor{}, p); err != nil {
		t.Fatal(err)
	}
	if b, _ = d.FS.ReadFile(appUnitPath(p.Domain)); !strings.Contains(string(b), "\nSlice=layte-acct-u") {
		t.Errorf("not in the login's slice:\n%s", b)
	}

	if _, err := d.appEnvSet(ctx, agent.Actor{}, AppEnvParams{AppRef: p.AppRef, SecretVars: map[string]string{"API": "hunter2", "B": "2"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.appEnvSet(ctx, agent.Actor{}, AppEnvParams{AppRef: p.AppRef, Remove: []string{"B"}}); err != nil {
		t.Fatal(err)
	}
	ref := AppStatusParams{AppRef: p.AppRef, Port: p.Port}
	got, err := d.appControl(ctx, agent.Actor{}, AppControlParams{ref, "start"})
	if err != nil || !got.(AppResult).OK {
		t.Fatalf("start: %+v %v", got, err)
	}
	st, err := d.appStatus(ctx, agent.Actor{}, ref)
	if err != nil {
		t.Fatal(err)
	}
	if s := st.(AppStatus); s.State != "active" || s.NodeVersion != "24.24.0" || s.HTTPStatus != 200 || !slices.Equal(s.Variables, []string{"API"}) {
		t.Errorf("status: %+v", s)
	}

	if _, err := d.appRemove(ctx, agent.Actor{}, p.AppRef); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{appUnitPath(p.Domain), appEnvPath(p.Domain), appLogrotate(p.Domain)} {
		if ok, _ := d.FS.Exists(f); ok {
			t.Errorf("%s left behind", f)
		}
	}
	if _, err := d.appRemove(ctx, agent.Actor{}, p.AppRef); err != nil {
		t.Errorf("removing twice: %v", err)
	}
}

// An app that dies says so, with the end of its log and no secrets in it.
func TestAppStartFails(t *testing.T) {
	d := devDeps(t)
	p := newAppSite(t, d)
	if _, err := d.appWrite(ctx, agent.Actor{}, p); err != nil {
		t.Fatal(err)
	}
	d.appEnvSet(ctx, agent.Actor{}, AppEnvParams{AppRef: p.AppRef, SecretVars: map[string]string{"API": "hunter2"}})
	d.FS.WriteFileAtomic("/home/apptest/app.test/logs/app.log", []byte("\x1b[31mError: bad token hunter2\x1b[0m\n"), 0o644)
	d.AppCheck = func(context.Context, string, int) (int, error) { return 0, errors.New("refused") }
	for result, want := range map[string]string{"exit-code": "exit code 1", "oom-kill": "more RAM"} {
		fr := d.Runner.(*system.FakeRunner)
		orig := fr.Handle
		fr.Handle = func(c system.Cmd) (system.Result, error) {
			if c.Bin == systemctl && c.Args[0] == "show" {
				return system.Result{Stdout: []byte("LoadState=loaded\nActiveState=activating\nResult=" + result + "\nExecMainStatus=1\nNRestarts=1\n")}, nil
			}
			return orig(c)
		}
		out, err := d.appControl(ctx, agent.Actor{}, AppControlParams{AppStatusParams{p.AppRef, p.Port}, "restart"})
		fr.Handle = orig
		if err != nil {
			t.Fatal(err)
		}
		r := out.(AppResult)
		if r.OK || !strings.Contains(r.Reason, want) || !slices.Equal(r.Output, []string{"Error: bad token ***"}) {
			t.Errorf("%s: %+v", result, r)
		}
	}
}

func TestListeningPorts(t *testing.T) {
	d := devDeps(t)
	d.FS.MkdirAll("/proc/net", 0o755)
	d.FS.WriteFileAtomic("/proc/net/tcp", []byte("  sl  local_address rem_address   st\n   0: 0100007F:5208 00000000:0000 0A 0\n   1: 00000000:5209 00000000:0000 0A 0\n   2: 0100007F:520A 0100007F:1234 01 0\n"), 0o644)
	d.FS.WriteFileAtomic("/proc/net/tcp6", []byte("  sl  local_address rem_address   st\n   0: 00000000000000000000000000000000:520B 00000000000000000000000000000000:0000 0A 0\n"), 0o644)
	want := map[int]bool{21000: false, 21001: true, 21003: true}
	if got := d.listeningPorts(); !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

func nodeArchive(t *testing.T, evil bool) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	add := func(name, body string, mode int64) {
		w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: mode, Size: int64(len(body))})
		w.Write([]byte(body))
	}
	const top = "node-v24.24.0-linux-x64/"
	add(top+"bin/node", "ELF", 0o755)
	add(top+"lib/node_modules/npm/bin/npm-cli.js", "npm", 0o644)
	add(top+"include/node/v8.h", "header", 0o644)
	if runtime.GOOS != "windows" { // needs a privilege there
		w.WriteHeader(&tar.Header{Name: top + "bin/npm", Typeflag: tar.TypeSymlink, Linkname: "../lib/node_modules/npm/bin/npm-cli.js"})
	}
	if evil {
		add(top+"../../evil", "x", 0o644)
	}
	w.Close()
	gz.Close()
	return b.Bytes()
}

func TestNodeDownload(t *testing.T) {
	archive := nodeArchive(t, true)
	sum := sha256.Sum256(archive)
	r := NodeRelease{Major: "24", Version: "24.24.0", sums: map[string]string{"amd64": hex.EncodeToString(sum[:])}}
	dir := filepath.Join(t.TempDir(), "node")
	n := func(body string) nodeDownload {
		return nodeDownload{dir: dir, baseURL: "https://example.org", arch: "amd64", client: &http.Client{Transport: roundTrip(body)}}
	}
	if err := n("something else").Ensure(ctx, r); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("wrong archive accepted: %v", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	if err := n(string(archive)).Ensure(ctx, r); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "24.24.0", "bin", "node")); string(b) != "ELF" {
		t.Errorf("node: %q", b)
	}
	for _, p := range []string{"24.24.0/include", "evil", "../evil"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
			t.Errorf("%s was unpacked", p)
		}
	}
	if err := n("nothing to download").Ensure(ctx, r); err != nil {
		t.Errorf("already installed: %v", err)
	}
	if err := (nodeDownload{dir: dir, arch: "riscv64"}).Ensure(ctx, NodeRelease{Version: "1.0.0"}); err == nil {
		t.Error("unknown architecture accepted")
	}
	for _, r := range nodeReleases {
		for _, arch := range []string{"amd64", "arm64"} {
			if len(r.sums[arch]) != 64 {
				t.Errorf("Node.js %s has no SHA-256 for %s", r.Version, arch)
			}
		}
	}
}

// Old Node.js versions go once nothing uses them; the server's own Node.js
// is never touched.
func TestPruneNode(t *testing.T) {
	d := devDeps(t)
	p := newAppSite(t, d)
	for _, v := range []string{"20.1.0", "22.1.0"} {
		d.FS.MkdirAll(nodeDir(v)+"/bin", 0o755)
	}
	d.FS.MkdirAll("/usr/bin", 0o755)
	d.FS.WriteFileAtomic("/usr/bin/node", nil, 0o755)
	d.FS.MkdirAll(systemdUnitDir, 0o755)
	d.FS.WriteFileAtomic(appUnitPath("old.test"), []byte("ExecStart=/x app-run /y "+nodeBin("22.1.0")+" server.js\n"), 0o644)
	if _, err := d.appWrite(ctx, agent.Actor{}, p); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]bool{nodeDir("20.1.0"): false, nodeDir("22.1.0"): true, nodeDir("24.24.0"): true, "/usr/bin/node": true} {
		if ok, _ := d.FS.Exists(f); ok != want {
			t.Errorf("%s exists = %v", f, ok)
		}
	}
}

// Packages are installed in the app's sandbox, never as root.
func TestAppPackages(t *testing.T) {
	d := devDeps(t)
	p := newAppSite(t, d)
	if _, err := d.appWrite(ctx, agent.Actor{}, p); err != nil {
		t.Fatal(err)
	}
	d.FS.WriteFileAtomic("/home/apptest/app.test/app/package-lock.json", []byte("{}"), 0o644)
	fr := d.Runner.(*system.FakeRunner)
	pp := AppPackagesParams{AppRef: p.AppRef, Node: "24", Build: true}
	if out, err := d.appPackages(ctx, agent.Actor{}, pp); err != nil || !out.(AppResult).OK {
		t.Fatalf("%+v %v", out, err)
	}
	var runs []string
	for _, c := range fr.CallList() {
		if strings.HasPrefix(c, systemdRunBin) {
			runs = append(runs, c)
		}
	}
	if len(runs) != 2 || !strings.HasSuffix(runs[0], "npm-cli.js ci --no-audit --no-fund --no-progress --include=dev") || !strings.HasSuffix(runs[1], "npm-cli.js run build") {
		t.Fatalf("commands: %q", runs)
	}
	for _, r := range runs {
		for _, want := range []string{"--property=User=apptest", "--property=NoNewPrivileges=yes", "--property=MemoryMax=", "--unit=layte-build.service", "--property=ProtectHome=tmpfs"} {
			if !strings.Contains(r, want) {
				t.Errorf("lacks %s: %s", want, r)
			}
		}
	}

	orig := fr.Handle
	fr.Handle = func(c system.Cmd) (system.Result, error) {
		if c.Bin == systemdRunBin {
			return system.Result{Stderr: []byte("Finished with result: oom-kill\n")}, &system.ExitError{Bin: c.Bin, ExitCode: 1}
		}
		return orig(c)
	}
	out, err := d.appPackages(ctx, agent.Actor{}, pp)
	if r, _ := out.(AppResult); err != nil || r.OK || !r.OutOfRAM || !strings.Contains(r.Reason, "more RAM") {
		t.Errorf("out of memory: %+v %v", out, err)
	}

	// A full server: say so, and still try with the smallest limit.
	d.FS.WriteFileAtomic("/proc/meminfo", []byte("MemTotal: 1014256 kB\nMemAvailable: 204800 kB\n"), 0o644)
	if spare, limit := d.spareMemoryMB(), d.buildMemoryMB(); spare != 200-buildReserveMB || limit != minBuildMB {
		t.Errorf("spare %d MB, limit %d MB", spare, limit)
	}

	buildMu.Lock()
	_, err = d.appPackages(ctx, agent.Actor{}, pp)
	buildMu.Unlock()
	if err == nil || !strings.Contains(err.Error(), "another build") {
		t.Errorf("two builds at once: %v", err)
	}
}

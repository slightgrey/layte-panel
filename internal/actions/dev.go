package actions

import (
	"context"
	"crypto/sha1"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/slightgrey/layte-panel/internal/system"
)

// Fixtures: a fake Ubuntu 24.04 host used by tests and `agent --dev`, so the
// agent never runs real commands on a developer's machine. The "all:" prefix
// includes dotfiles (the .keep files that make empty dirs exist).
//
//go:embed all:fixtures
var fixturesFS embed.FS

// DevDeps returns fake dependencies rooted at dir (e.g. ./.dev/fakeroot).
// On first use dir is seeded with the embedded fake host, after which it is a
// normal directory: sites created in dev mode are written there and show up
// on the next scan. Commands are answered by a fake runner.
func DevDeps(dir string) (Deps, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return Deps{}, err
	}
	if err := seedFakeRoot(dir); err != nil {
		return Deps{}, err
	}
	root, err := system.OpenRootFS(dir)
	if err != nil {
		return Deps{}, err
	}
	root.NoChown = true
	// Windows needs a special privilege for real symlinks.
	root.EmulateSymlinks = runtime.GOOS == "windows"
	if err := seedFakeCerts(root); err != nil {
		return Deps{}, err
	}

	cmds, _ := fs.Sub(fixturesFS, "fixtures/commands")
	return Deps{
		Runner:   &system.FakeRunner{Handle: devHandler(cmds, root)},
		FS:       root,
		Users:    system.DirUsers{FS: root},
		WPCLI:    devTool{wpCLI, root},
		Composer: devTool{composer, root},
		Node:     devNode{root},
		FileOps:  localFileOps{base: absDir},
		Now:      time.Now,
		// Dev sites aren't served, so they always "answer" 200.
		SiteCheck:      func(context.Context, string, bool) (int, error) { return 200, nil },
		AppCheck:       func(_ context.Context, domain string, _ int) (int, error) { return devAppCheck(root, domain) },
		SelfBin:        devSelfBin,
		Version:        "1.0.0",
		Releases:       devReleases{},
		InterfaceAddrs: devInterfaceAddrs,
	}, nil
}

// seedFakeRoot copies embedded fixtures (except commands/) that are missing
// from dir. Existing files are left alone, so dev changes survive restarts
// and new fixtures appear after an upgrade.
func seedFakeRoot(dir string) error {
	err := fs.WalkDir(fixturesFS, "fixtures", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relPath := strings.TrimPrefix(strings.TrimPrefix(p, "fixtures"), "/")
		if relPath == "commands" && d.IsDir() {
			return fs.SkipDir
		}
		dst := filepath.Join(dir, filepath.FromSlash(relPath))
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if _, err := os.Lstat(dst); err == nil {
			return nil // already there
		}
		b, err := fixturesFS.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		return fmt.Errorf("seed fake root %s: %w", dir, err)
	}
	return nil
}

// fixtureCommands maps "bin args" → fixture file under commands/.
// A ".stderr.txt" suffix means the output goes to stderr (like nginx -v).
var fixtureCommands = map[string]string{
	"/usr/sbin/nginx -v":             "nginx-v.stderr.txt",
	"/usr/bin/php8.3 -v":             "php8.3-v.txt",
	"/usr/bin/php8.2 -v":             "php8.2-v.txt",
	"/usr/bin/mysql --version":       "mysql-version.txt",
	"/usr/bin/certbot --version":     "certbot-version.txt",
	"/usr/bin/apt list --upgradable": "apt-upgradable.txt",
}

// devHandler answers read commands from fixtures and pretends mutating
// commands (config tests, reloads, useradd, mysql, wp-cli) succeed. Commands
// that create or delete users mirror the change in the fake root, so DirUsers
// sees them.
func devHandler(cmds fs.FS, root system.FS) func(system.Cmd) (system.Result, error) {
	var handle func(c system.Cmd) (system.Result, error)
	handle = func(c system.Cmd) (system.Result, error) {
		// systemd-run (outsideSandbox): answer the command it wraps.
		if c.Bin == systemdRunBin {
			if i := slices.Index(c.Args, "--"); i >= 0 && i+1 < len(c.Args) {
				inner := system.Cmd{Bin: c.Args[i+1], Args: c.Args[i+2:]}
				for _, a := range c.Args[:i] {
					if e, ok := strings.CutPrefix(a, "--setenv="); ok {
						inner.Env = append(inner.Env, e)
					}
					if dir, ok := strings.CutPrefix(a, "--working-directory="); ok {
						inner.Dir = dir
					}
				}
				return handle(inner)
			}
		}
		if c.Bin == dpkgBin {
			return system.Result{}, nil // dpkg --configure -a: nothing to finish in dev
		}
		if file, ok := fixtureCommands[c.String()]; ok {
			b, err := fs.ReadFile(cmds, file)
			if err != nil {
				return system.Result{}, err
			}
			if strings.HasSuffix(file, ".stderr.txt") {
				return system.Result{Stderr: b}, nil
			}
			return system.Result{Stdout: b}, nil
		}
		args := c.Args
		if c.Bin == devSelfBin && len(args) > 0 && args[0] == "self-update" {
			return system.Result{}, fakeSelfUpdate(root)
		}
		if res, ok, err := fakeApp(root, c); ok {
			return res, err
		}
		switch {
		case c.Bin == systemctl && len(args) > 0 && args[0] == "show":
			b, err := fs.ReadFile(cmds, "systemctl-show.txt")
			return system.Result{Stdout: b}, err
		case c.Bin == systemctl && slices.Equal(args, []string{"is-active", "sshguard"}):
			return system.Result{Stdout: []byte("active\n")}, nil
		case c.Bin == nftBin && slices.Equal(args, []string{"list", "set", "ip", "sshguard", "attackers"}):
			b, err := fs.ReadFile(cmds, "nft-sshguard-ip.txt")
			return system.Result{Stdout: b}, err
		case c.Bin == journalctlBin && slices.Contains(args, "sshguard"):
			b, err := fs.ReadFile(cmds, "journalctl-sshguard.txt")
			return system.Result{Stdout: b}, err
		case c.Bin == systemctl: // reload/restart
			return system.Result{}, nil
		case c.Bin == nginxBin && len(args) == 1 && args[0] == "-t":
			return system.Result{Stderr: []byte("nginx: configuration file /etc/nginx/nginx.conf test is successful\n")}, nil
		case c.Bin == nginxBin && len(args) == 1 && args[0] == "-T":
			return fakeNginxDump(root)
		case strings.HasPrefix(path.Base(c.Bin), "php-fpm") && len(args) >= 1 && args[0] == "-t":
			return system.Result{Stderr: []byte("NOTICE: configuration file test is successful\n")}, nil
		case c.Bin == useraddBin && len(args) > 0:
			u := args[len(args)-1]
			return system.Result{}, root.MkdirAll("/home/"+u, 0o750)
		case c.Bin == userdelBin && len(args) > 0:
			u := args[len(args)-1]
			return system.Result{}, root.RemoveAll("/home/" + u)
		case c.Bin == mysqlBin:
			return fakeMySQL(root, c)
		case c.Bin == mysqldumpBin:
			return fakeMySQLDump(root, c)
		case c.Bin == chownBin:
			return system.Result{}, nil // the fake root doesn't track owners
		case c.Bin == aptGetBin && slices.Equal(args, []string{"install", "-y", "--no-install-recommends", "quota"}):
			return system.Result{}, root.WriteFileAtomic(setquotaBin, []byte("#!/bin/sh\n"), 0o755)
		case c.Bin == aptGetBin:
			return fakeAptGet(root, cmds, args)
		case c.Bin == needrestartBin:
			return system.Result{Stdout: []byte("NEEDRESTART-VER: 3.6\nNEEDRESTART-KSTA: 1\n")}, nil
		case c.Bin == duBin:
			return fakeDu(root, c), nil
		case c.Bin == findBin && len(args) > 0:
			// Largest files: two made-up ones under the folder asked for.
			dir := strings.TrimSuffix(args[0], "/")
			return system.Result{Stdout: []byte(fmt.Sprintf("734003200\t%s/backup-old.tar.gz\n52428800\t%s/debug.log\n", dir, dir))}, nil
		case c.Bin == ufwBin:
			return fakeUFWCmd(root, c)
		case c.Bin == unattendedUpgradeBin:
			return fakeUnattendedUpgrade()
		case c.Bin == gpasswdBin, c.Bin == groupaddBin, c.Bin == "/usr/bin/id":
			return fakeGroups(root, c)
		case c.Bin == usermodBin, c.Bin == chpasswdBin:
			return system.Result{}, nil
		case c.Bin == sshdBin && len(args) > 0 && args[0] == "-t":
			return system.Result{}, nil
		case c.Bin == sshdBin && len(args) > 0 && args[0] == "-T":
			return system.Result{Stdout: []byte("port 22\npasswordauthentication yes\n")}, nil
		case c.Bin == redisCliBin:
			switch {
			case slices.Contains(args, "DBSIZE"):
				return system.Result{Stdout: []byte("42\n")}, nil
			case slices.Contains(args, "INFO"):
				return system.Result{Stdout: []byte("# Memory\r\nused_memory:1572864\r\n")}, nil
			}
			return system.Result{Stdout: []byte("OK\n")}, nil
		case c.Bin == findmntBin && slices.Contains(args, "--verify"):
			return system.Result{Stdout: []byte("Success, no errors or warnings detected\n")}, nil
		case c.Bin == findmntBin:
			return system.Result{Stdout: []byte("/ ext4 rw,relatime" + devQuotaOpt(root) + "\n")}, nil
		case c.Bin == mountBinPath && len(args) > 1 && args[0] == "-o" && args[1] == "remount":
			return system.Result{}, nil
		case c.Bin == busctlBin && slices.Contains(args, "CancelScheduledShutdown"):
			return system.Result{Stdout: []byte("b true\n")}, root.Remove(shutdownScheduled)
		case c.Bin == busctlBin && slices.Contains(args, "ScheduleShutdown"):
			root.MkdirAll(path.Dir(shutdownScheduled), 0o755)
			at, _ := strconv.ParseInt(args[len(args)-1], 10, 64)
			return system.Result{}, root.WriteFileAtomic(shutdownScheduled, []byte(fmt.Sprintf("USEC=%d\nWARN_WALL=1\nMODE=reboot\n", at)), 0o644)
		case c.Bin == modprobeBin: // the dev kernel "has" every module
			return system.Result{}, nil
		case c.Bin == quotacheckBin:
			return system.Result{}, root.WriteFileAtomic("/aquota.user", []byte{}, 0o600)
		case c.Bin == quotaonBin && slices.Contains(args, "--print-state"):
			state := "off"
			if ok, _ := root.Exists("/var/lib/layte-dev/quota-on"); ok {
				state = "on"
			}
			return system.Result{Stdout: []byte("user quota on / (/dev/vda1) is " + state + "\n")}, nil
		case c.Bin == quotaoffBin:
			return system.Result{}, root.Remove("/var/lib/layte-dev/quota-on")
		case c.Bin == quotaonBin:
			root.MkdirAll("/var/lib/layte-dev", 0o755)
			return system.Result{}, root.WriteFileAtomic("/var/lib/layte-dev/quota-on", []byte("1"), 0o644)
		case c.Bin == setquotaBin && len(args) >= 4:
			root.MkdirAll("/var/lib/layte-dev/quota", 0o755)
			return system.Result{}, root.WriteFileAtomic("/var/lib/layte-dev/quota/"+args[1], []byte(args[3]), 0o644)
		case c.Bin == quotaBin:
			return devQuota(root, args[len(args)-1]), nil
		case c.Bin == mountpointBin:
			return system.Result{}, &system.ExitError{Bin: c.Bin, ExitCode: 1} // nothing is mounted in dev
		case strings.HasPrefix(c.Bin, "/usr/bin/php") && slices.Equal(args, []string{"-m"}):
			return system.Result{Stdout: []byte("[PHP Modules]\nctype\ncurl\ndom\nfileinfo\nmbstring\nmysqli\nopenssl\nPDO\npdo_mysql\nsession\ntokenizer\nxml\nzip\n\n[Zend Modules]\n")}, nil
		case strings.HasPrefix(c.Bin, "/usr/bin/php") && len(args) > 0 && args[0] == composer.path:
			return fakeComposer(root, c)
		case strings.HasPrefix(c.Bin, "/usr/bin/php") && slices.Contains(args, filamentUserPHP):
			return fakeFilament(root, c)
		case strings.HasPrefix(c.Bin, "/usr/bin/php") && len(args) > 0 && args[0] == "artisan":
			return system.Result{}, nil
		case strings.HasPrefix(c.Bin, "/usr/bin/php") && len(args) > 0 && strings.HasSuffix(args[0], ".phar"):
			return fakeWP(root, c)
		case c.Bin == "/usr/bin/certbot" && len(args) > 0 && args[0] != "--version":
			return fakeCertbot(root, c)
		}
		return system.Result{}, fmt.Errorf("run %s: %w", c.Bin, system.ErrNotFound)
	}
	return handle
}

const devSelfBin = "/usr/local/bin/layte"

// fakeApp answers systemctl for a Node.js app's service (one file per app
// remembers whether it "runs") and pretends its builds work.
func fakeApp(root system.FS, c system.Cmd) (res system.Result, ok bool, err error) {
	if c.Bin == devSelfBin && len(c.Args) > 0 && c.Args[0] == "app-run" {
		time.Sleep(300 * time.Millisecond)
		return res, true, fakeDeploy(root, c)
	}
	if c.Bin != systemctl || len(c.Args) < 2 {
		return res, false, nil
	}
	unit := c.Args[len(c.Args)-1]
	if !strings.HasPrefix(unit, appUnitPrefix) || len(c.Args) > 4 {
		return res, false, nil // e.g. the Services page asks about many units at once
	}
	const dir = "/var/lib/layte-dev/app"
	set := func(state string) error {
		root.MkdirAll(dir, 0o755)
		return root.WriteFileAtomic(dir+"/"+unit, []byte(state), 0o644)
	}
	switch c.Args[0] {
	case "restart", "start":
		return res, true, set("active")
	case "disable", "stop":
		return res, true, set("inactive")
	case "show":
		if ok, _ := root.Exists(systemdUnitDir + "/" + unit); !ok {
			return system.Result{Stdout: []byte("LoadState=not-found\nActiveState=inactive\n")}, true, nil
		}
		state, enabled := "inactive", "disabled"
		if b, err := root.ReadFile(dir + "/" + unit); err == nil && string(b) == "active" {
			state, enabled = "active", "enabled"
		}
		return system.Result{Stdout: []byte("LoadState=loaded\nActiveState=" + state + "\nUnitFileState=" + enabled +
			"\nResult=success\nExecMainStatus=0\nNRestarts=0\nMemoryCurrent=56623104\nActiveEnterTimestamp=Thu 2026-11-13 08:12:41 UTC\n")}, true, nil
	}
	return res, true, nil
}

// fakeDeploy leaves the files a git clone or an npm run build would.
func fakeDeploy(root system.FS, c system.Cmd) error {
	write := func(name, content string) error {
		if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
			return err
		}
		return root.WriteFileAtomic(name, []byte(content), 0o644)
	}
	switch {
	case slices.Contains(c.Args, "clone"):
		dir := c.Args[len(c.Args)-1]
		project, _, _ := strings.Cut(dir, "/"+releasesDir+"/")
		if ok, _ := root.Exists(project + "/artisan"); ok { // a Laravel site: the repository has one too
			if err := errors.Join(
				write(dir+"/artisan", "#!/usr/bin/env php\n<?php // fake Laravel (dev mode)\n"),
				write(dir+"/composer.json", "{}\n"),
				write(dir+"/public/index.php", "<?php // Built from Git\n"),
				write(dir+"/"+filamentDir+"/composer.json", "{}\n"),
				write(dir+"/storage/logs/.gitkeep", "")); err != nil {
				return err
			}
		}
		return errors.Join(
			write(dir+"/package.json", `{"name":"demo","scripts":{"build":"vite build","start":"node server.js"}}`+"\n"),
			write(dir+"/.git/HEAD", "ref: refs/heads/main\n"),
			write(dir+"/.git/refs/heads/main", fmt.Sprintf("%x\n", sha1.Sum([]byte(time.Now().String())))))
	case len(c.Args) > 1 && slices.Equal(c.Args[len(c.Args)-2:], []string{"run", "build"}):
		if ok, _ := root.Exists(c.Dir + "/artisan"); ok {
			return write(c.Dir+"/"+laravelAssets, "{}\n")
		}
		return write(c.Dir+"/dist/index.html", "<!doctype html><title>Demo</title><h1>Built from Git</h1>\n")
	}
	return nil
}

// fakeFilament remembers the users it "creates", so a second one with the
// same email is refused.
func fakeFilament(root system.FS, c system.Cmd) (system.Result, error) {
	var in struct{ Email string }
	if err := json.Unmarshal(c.Stdin, &in); err != nil {
		return system.Result{}, err
	}
	out := AdminUser{Allowed: true, URL: "https://" + path.Base(c.Dir) + "/admin/login", ModelFile: "app/Models/User.php"}
	name := "/var/lib/layte-dev/filament/" + path.Base(c.Dir)
	users, _ := root.ReadFile(name)
	if strings.Contains(string(users), in.Email+"\n") {
		out = AdminUser{Problem: "exists"}
	}
	root.MkdirAll(path.Dir(name), 0o755)
	if err := root.WriteFileAtomic(name, append(users, in.Email+"\n"...), 0o644); err != nil {
		return system.Result{}, err
	}
	b, _ := json.Marshal(out)
	time.Sleep(300 * time.Millisecond)
	return system.Result{Stdout: []byte("\n" + adminMark + string(b) + "\n")}, nil
}

func devAppCheck(root system.FS, domain string) (int, error) {
	if b, err := root.ReadFile("/var/lib/layte-dev/app/" + appUnit(domain)); err == nil && string(b) == "active" {
		return 200, nil
	}
	return 0, fmt.Errorf("connection refused")
}

// devQuotaOpt is ",usrquota" once the fake fstab has it.
func devQuotaOpt(root system.FS) string {
	if b, err := root.ReadFile(fstabPath); err == nil && strings.Contains(string(b), "usrquota") {
		return ",usrquota"
	}
	return ""
}

// devQuota: a user with a fake limit uses what its site folders "hold".
func devQuota(root system.FS, user string) system.Result {
	hard, err := root.ReadFile("/var/lib/layte-dev/quota/" + user)
	if err != nil {
		return system.Result{Stdout: []byte("Disk quotas for user " + user + " (uid 1001): none\n")}
	}
	// Used: what fakeDu says each of the user's site folders holds, so the
	// plan matches the sites' "Size on disk".
	dirs, _ := root.Glob("/home/" + user + "/*")
	var usedKB int64
	for _, d := range dirs {
		if fi, err := root.Lstat(d); err == nil && fi.IsDir() {
			usedKB += 51_200_000 / 1024
		}
	}
	return system.Result{Stdout: []byte(fmt.Sprintf("Disk quotas for user %s (uid 1001):\n     Filesystem  blocks   quota   limit   grace   files   quota   limit   grace\n      /dev/vda1 %d       0 %s       0      10       0       0       0\n",
		user, usedKB, strings.TrimSpace(string(hard))))}
}

// fakeDu reports made-up but stable sizes: the whole site is the sum of its
// folders plus a little, so the overview's breakdown adds up.
func fakeDu(root system.FS, c system.Cmd) system.Result {
	var paths []string
	oneLevel := false
	for i, a := range c.Args {
		if a == "--" {
			paths = c.Args[i+1:]
		}
		oneLevel = oneLevel || a == "--max-depth=1"
	}
	if oneLevel && len(paths) == 1 {
		// The dashboard's disk breakdown: each subfolder of the fake root,
		// with a made-up but stable size, then the folder's own total.
		var b strings.Builder
		var total int64
		subs, _ := root.Glob(strings.TrimSuffix(paths[0], "/") + "/*")
		for _, s := range subs {
			if fi, err := root.Lstat(s); err != nil || !fi.IsDir() {
				continue
			}
			n := int64(len(path.Base(s))*7919%900+10) * 1_048_576
			total += n
			fmt.Fprintf(&b, "%d\t%s\n", n, s)
		}
		fmt.Fprintf(&b, "%d\t%s\n", total+4096, paths[0])
		return system.Result{Stdout: []byte(b.String())}
	}
	size := func(p string) int64 {
		switch path.Base(p) {
		case "public":
			return 48_300_000
		case "logs":
			return 2_150_000
		case "tmp":
			return 640_000
		}
		return 51_200_000
	}
	var b strings.Builder
	for _, p := range paths {
		fmt.Fprintf(&b, "%d\t%s\n", size(p), p)
	}
	return system.Result{Stdout: []byte(b.String())}
}

// fakeAptGet answers apt-get in dev mode: simulations from fixtures, and a
// pretend install/update that changes nothing.
func fakeAptGet(root system.FS, cmds fs.FS, args []string) (system.Result, error) {
	switch {
	case slices.Contains(args, "--simulate") && slices.Contains(args, "install"):
		b, err := fs.ReadFile(cmds, "apt-get-sim-install-kept.txt")
		return system.Result{Stdout: b}, err
	case slices.Contains(args, "--simulate"):
		b, err := fs.ReadFile(cmds, "apt-get-sim-upgrade.txt")
		return system.Result{Stdout: b}, err
	case slices.Contains(args, "update"):
		return system.Result{Stdout: []byte("Hit:1 http://archive.ubuntu.com/ubuntu noble InRelease\nReading package lists...\n")}, nil
	}
	if slices.Contains(args, "install") && !slices.Contains(args, "--only-upgrade") {
		// Packages the object cache installs: leave the files they'd create.
		for _, a := range args {
			if a == "redis-server" {
				root.MkdirAll("/usr/bin", 0o755)
				root.WriteFileAtomic(redisServerBin, []byte("#!/bin/sh\n"), 0o755)
			}
			if v, ok := strings.CutSuffix(strings.TrimPrefix(a, "php"), "-redis"); ok && phpVersionRe.MatchString(v) {
				root.MkdirAll("/etc/php/"+v+"/mods-available", 0o755)
				root.WriteFileAtomic(redisExtIni(v), []byte("extension=redis.so\n"), 0o644)
			}
		}
	}
	time.Sleep(time.Second) // pretend to download and install
	return system.Result{Stdout: []byte("Setting up nginx (1.24.0-2ubuntu7.1) ...\n(dev mode: nothing was really installed)\n")}, nil
}

// fakeGroups mimics groupadd, gpasswd --add/--delete and id -nG with one
// file per group (its members) under /var/lib/layte-dev/groups.
func fakeGroups(root system.FS, c system.Cmd) (system.Result, error) {
	const dir = "/var/lib/layte-dev/groups"
	root.MkdirAll(dir, 0o755)
	members := func(g string) []string {
		b, _ := root.ReadFile(dir + "/" + g)
		return strings.Fields(string(b))
	}
	save := func(g string, m []string) error {
		return root.WriteFileAtomic(dir+"/"+g, []byte(strings.Join(m, "\n")), 0o644)
	}
	a := c.Args
	switch {
	case c.Bin == groupaddBin && len(a) > 0:
		g := a[len(a)-1]
		if ok, _ := root.Exists(dir + "/" + g); !ok {
			return system.Result{}, save(g, nil)
		}
		return system.Result{}, nil
	case c.Bin == gpasswdBin && len(a) == 3 && a[0] == "--add":
		m := members(a[2])
		if !slices.Contains(m, a[1]) {
			m = append(m, a[1])
		}
		return system.Result{}, save(a[2], m)
	case c.Bin == gpasswdBin && len(a) == 3 && a[0] == "--delete":
		m := members(a[2])
		if !slices.Contains(m, a[1]) {
			return system.Result{Stderr: []byte("gpasswd: user is not a member\n")}, &system.ExitError{Bin: c.Bin, ExitCode: 3}
		}
		return system.Result{}, save(a[2], slices.DeleteFunc(m, func(u string) bool { return u == a[1] }))
	case c.Bin == "/usr/bin/id" && len(a) == 2 && a[0] == "-nG":
		groups := []string{a[1]}
		files, _ := root.Glob(dir + "/*")
		for _, f := range files {
			if slices.Contains(members(path.Base(f)), a[1]) {
				groups = append(groups, path.Base(f))
			}
		}
		return system.Result{Stdout: []byte(strings.Join(groups, " ") + "\n")}, nil
	}
	return system.Result{}, nil // other gpasswd uses (e.g. nginx into a site group)
}

// devInterfaceAddrs fakes a droplet's addresses (documentation ranges):
// public IPv4 + IPv6, the private anchor IP and loopback.
func devInterfaceAddrs() ([]net.Addr, error) {
	var out []net.Addr
	for _, c := range []string{"127.0.0.1/8", "203.0.113.10/20", "10.17.0.5/16", "2001:db8::1/64", "::1/128"} {
		ip, n, err := net.ParseCIDR(c)
		if err != nil {
			return nil, err
		}
		n.IP = ip
		out = append(out, n)
	}
	return out, nil
}

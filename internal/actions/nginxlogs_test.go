package actions

import (
	"runtime"
	"strings"
	"testing"

	"github.com/slightgrey/layte-panel/internal/agent"
)

func TestNginxLogsOutsideSiteFolder(t *testing.T) {
	d := devDeps(t)
	cfg := SiteConfigParams{Domain: "a.test", Username: "atest", PHPVersion: "8.3"}
	const access, errlog = "/var/log/nginx/layte-a.test.access.log", "/var/log/nginx/layte-a.test.error.log"
	other := "/var/log/nginx/layte-b.test.access.log"
	d.FS.WriteFileAtomic(other, []byte("b\n"), 0o640)

	if _, err := d.nginxVhostWrite(ctx, agent.Actor{}, cfg); err != nil {
		t.Fatal(err)
	}
	vhostPath, _ := d.vhostFiles("a.test")
	vhost, _ := d.FS.ReadFile(vhostPath)
	for _, want := range []string{"access_log " + access + ";", "error_log  " + errlog + ";", "disable_symlinks if_not_owner from=$document_root;"} {
		if !strings.Contains(string(vhost), want) {
			t.Errorf("vhost lacks %q", want)
		}
	}
	if strings.Contains(string(vhost), "/logs/") {
		t.Error("nginx still logs into the site's folder")
	}
	for _, p := range []string{access, errlog} {
		fi, err := d.FS.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o640 {
			t.Errorf("%s: mode %v", p, fi.Mode())
		}
	}

	// Another write keeps what was logged.
	d.FS.WriteFileAtomic(access, []byte("line\n"), 0o640)
	cfg.PHPVersion = "8.2"
	if _, err := d.nginxVhostWrite(ctx, agent.Actor{}, cfg); err != nil {
		t.Fatal(err)
	}
	if b, _ := d.FS.ReadFile(access); string(b) != "line\n" {
		t.Errorf("access log after a second write: %q", b)
	}

	// Removing the site removes its logs, rotated ones too, and no other's.
	d.FS.WriteFileAtomic(access+".2.gz", []byte("x"), 0o640)
	if _, err := d.nginxVhostRemove(ctx, agent.Actor{}, DomainParams{Domain: "a.test"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{access, errlog, access + ".2.gz"} {
		if ok, _ := d.FS.Exists(p); ok {
			t.Errorf("%s left behind", p)
		}
	}
	if ok, _ := d.FS.Exists(other); !ok {
		t.Error("another site's log was removed")
	}
}

func TestLogSourcesOfTakenOverSite(t *testing.T) {
	d := devDeps(t)
	if _, err := adoptShop(t, d); err != nil {
		t.Fatal(err)
	}
	if _, err := takeoverShop(t, d); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"/var/log/nginx/layte-shop.example.org.access.log": "access log",
		"/var/log/nginx/layte-shop.example.org.error.log":  "error log",
		"/home/shopexampleorg/logs/access.log":             "old access log",
		"/home/shopexampleorg/logs/cron.log":               "cron",
	}
	for p := range want {
		d.FS.WriteFileAtomic(p, []byte("x\n"), 0o640)
	}
	out, err := d.logsSources(ctx, agent.Actor{}, agent.NoParams{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range out.([]LogSource) {
		if s.Domain == "shop.example.org" {
			got[s.Path] = s.Label
		}
	}
	for p, label := range want {
		if got[p] != label {
			t.Errorf("%s: label %q, want %q", p, got[p], label)
		}
	}
}

func TestLogsReadStaysWithTheUser(t *testing.T) {
	d := devDeps(t)
	d.FS.MkdirAll("/home/atest/a.test/logs", 0o750)
	d.FS.WriteFileAtomic("/home/atest/a.test/logs/cron.log", []byte("mine\n"), 0o640)
	d.FS.MkdirAll("/home/btest/b.test/logs", 0o750)
	d.FS.WriteFileAtomic("/home/btest/b.test/logs/app.log", []byte("secret\n"), 0o640)
	d.FS.WriteFileAtomic("/var/log/nginx/layte-b.test.access.log", []byte("secret\n"), 0o640)

	for link, tc := range map[string]struct {
		target string
		ok     bool
	}{
		"own.log":   {"/home/atest/a.test/logs/cron.log", true},
		"other.log": {"/home/btest/b.test/logs/app.log", false},
		"nginx.log": {"/var/log/nginx/layte-b.test.access.log", false},
	} {
		p := "/home/atest/a.test/logs/" + link
		if err := d.FS.Symlink(tc.target, p); err != nil {
			t.Fatal(err)
		}
		_, err := d.logsRead(ctx, agent.Actor{}, LogReadParams{Path: p, Offset: -1})
		if (err == nil) != tc.ok {
			t.Errorf("%s -> %s: err = %v", link, tc.target, err)
		}
	}
}

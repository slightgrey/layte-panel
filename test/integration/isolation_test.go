//go:build integration

package integration

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/sites"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/system"
)

func runAs(t *testing.T, user string, args ...string) (string, error) {
	t.Helper()
	out, err := exec.Command("runuser", append([]string{"-u", user, "--"}, args...)...).CombinedOutput()
	return string(out), err
}

// TestNginxStaysInsideTheSite: a site's user can't use links to make nginx
// read another site's files or write logs anywhere, and a site whose vhost is
// from before that gets the new one.
func TestNginxStaysInsideTheSite(t *testing.T) {
	const a, b = "links-a.test", "links-b.test"
	e := setup(t)
	ctx := context.Background()
	versions := phpVersions(t)
	php := versions[len(versions)-1]
	siteA := newSite(t, e, sites.CreateRequest{Domain: a, PHPVersion: php}, "/var/log/nginx/layte-"+a+".access.log", "/var/log/nginx/layte-"+a+".error.log")
	siteB := newSite(t, e, sites.CreateRequest{Domain: b, PHPVersion: php})
	pubA, pubB := "/home/"+siteA.SystemUser+"/"+a+"/public", "/home/"+siteB.SystemUser+"/"+b+"/public"
	vhost := "/etc/nginx/sites-available/layte-" + a + ".conf"
	accessLog := "/var/log/nginx/layte-" + a + ".access.log"

	writeAs(t, siteB.SystemUser, pubB+"/secret.txt", "b-secret")
	writeAs(t, siteA.SystemUser, pubA+"/own.txt", "a-own")
	writeAs(t, siteA.SystemUser, pubA+"/hello.php", "<?php echo 'php-ok';")
	for link, target := range map[string]string{"theirs.txt": pubB + "/secret.txt", "mine.txt": pubA + "/own.txt", "dir": pubB} {
		if out, err := runAs(t, siteA.SystemUser, "ln", "-s", target, pubA+"/"+link); err != nil {
			t.Fatal(out)
		}
	}
	checkLinks := func() {
		t.Helper()
		for _, p := range []string{"/theirs.txt", "/dir/secret.txt"} {
			if body := getPath(t, a, p); strings.Contains(body, "b-secret") {
				t.Errorf("GET %s shows the other site's file: %.100s", p, body)
			}
		}
		if body := getPath(t, a, "/mine.txt"); !strings.Contains(body, "a-own") {
			t.Errorf("a link to the user's own file: %.100s", body)
		}
		if body := getPath(t, a, "/hello.php"); !strings.Contains(body, "php-ok") {
			t.Errorf("PHP: %.100s", body)
		}
	}
	checkLinks()

	// logged waits for a line in the site's log: nginx writes it after answering.
	logged := func(want string) {
		t.Helper()
		for range 30 {
			if b, _ := os.ReadFile(accessLog); strings.Contains(string(b), want) {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		b, _ := os.ReadFile(accessLog)
		t.Errorf("%q isn't in %s:\n%s", want, accessLog, b)
	}

	// Its log: written, and closed to other site users.
	logged("/mine.txt")
	closed := func() {
		t.Helper()
		fi, err := os.Stat(accessLog)
		if err != nil {
			t.Fatal(err)
		}
		if owner, _ := system.Owner(fi); fi.Mode().Perm() != 0o640 || owner.GID != 4 {
			t.Errorf("%s: mode %v, gid %d", accessLog, fi.Mode().Perm(), owner.GID)
		}
		if out, err := runAs(t, siteB.SystemUser, "cat", accessLog); err == nil {
			t.Errorf("another site's user read it: %.100s", out)
		}
	}
	closed()

	// Back to a vhost from before: links followed, logs in the site's folder,
	// where the user swaps the log for a link to a file only root can write.
	const proof = "/root/layte-it-proof.txt"
	os.Remove(proof)
	t.Cleanup(func() { os.Remove(proof) })
	cur, err := os.ReadFile(vhost)
	if err != nil {
		t.Fatal(err)
	}
	logs := "/home/" + siteA.SystemUser + "/" + a + "/logs/"
	old := strings.NewReplacer("disable_symlinks if_not_owner from=$document_root;", "",
		accessLog, logs+"access.log", "/var/log/nginx/layte-"+a+".error.log", logs+"error.log").Replace(string(cur))
	if err := os.WriteFile(vhost, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	reload := func() {
		t.Helper()
		nginxTestOK(t)
		if out, err := exec.Command("systemctl", "reload", "nginx").CombinedOutput(); err != nil {
			t.Fatalf("%s", out)
		}
		time.Sleep(2 * time.Second)
	}
	reload()
	if out, err := runAs(t, siteA.SystemUser, "ln", "-sfn", proof, logs+"access.log"); err != nil {
		t.Fatal(out)
	}
	if body := getPath(t, a, "/theirs.txt"); !strings.Contains(body, "b-secret") {
		t.Fatalf("the old vhost should follow the link, or this test proves nothing: %.100s", body)
	}

	e.svc.RefreshVhosts(ctx, 1, time.Second)
	if v, _ := e.st.Setting(ctx, store.SettingVhostVersion); v == "" {
		t.Fatal("the refresh didn't finish")
	}
	if now, _ := os.ReadFile(vhost); string(now) != string(cur) {
		t.Errorf("vhost after the refresh:\n%s", now)
	}
	os.Remove(proof) // (nginx may have opened it while it still ran the old vhost)
	reload()
	req, _ := http.NewRequest("GET", "http://127.0.0.1/", nil)
	req.Host = a
	req.Header.Set("User-Agent", "it-marker")
	if resp, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
	}
	logged("it-marker")
	if _, err := os.Lstat(proof); err == nil {
		t.Errorf("nginx still writes through the site user's link to %s", proof)
	}
	checkLinks()

	// The nginx package's logrotate rule covers it, and keeps it closed.
	if out, err := exec.Command("logrotate", "-f", "/etc/logrotate.d/nginx").CombinedOutput(); err != nil {
		t.Fatalf("logrotate: %s", out)
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(accessLog + ".1"); err != nil {
		t.Error(err)
	}
	getPath(t, a, "/after-rotate")
	logged("/after-rotate")
	closed()
}

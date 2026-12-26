//go:build integration

// Package integration tests real system actions against a running
// layte-agent on an Ubuntu 24.04 VM. NEVER run this on your own machine.
//
//	make vm-up && make vm-deploy && make test-integration
//
// It builds a test binary on your machine, copies it into the VM and runs it
// as root there.
package integration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/jobs"
	"github.com/slightgrey/layte-panel/internal/pagecache"
	"github.com/slightgrey/layte-panel/internal/sites"
	"github.com/slightgrey/layte-panel/internal/store"
	"github.com/slightgrey/layte-panel/internal/system"
)

const domain = "layte-it.test"

type env struct {
	svc    *sites.Service
	st     *store.Store
	runner *jobs.Runner
	actor  agent.Actor
}

func agentSocket() string {
	if s := os.Getenv("LAYTE_AGENT_SOCKET"); s != "" {
		return s
	}
	return "/run/layte/agent.sock"
}

func setup(t *testing.T) *env {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("run as root inside the test VM")
	}
	sock := agentSocket()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "it.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	runner := jobs.New(ctx, st, slog.New(slog.NewTextHandler(os.Stderr, nil)), 2)
	ag := &agent.Client{SocketPath: sock}
	return &env{svc: &sites.Service{Store: st, Agent: ag, Jobs: runner}, st: st, runner: runner, actor: agent.Actor{Username: "integration"}}
}

func (e *env) wait(t *testing.T, jobID string) {
	t.Helper()
	e.runner.Wait()
	row, err := e.st.JobByID(context.Background(), jobID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "succeeded" {
		t.Fatalf("job %s %s: %s\nevents: %s", row.Kind, row.Status, row.Error, row.EventsJSON)
	}
}

// foreignChecksums hashes every non-Layte nginx/PHP config, to prove they're untouched.
func foreignChecksums(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, pattern := range []string{"/etc/nginx/sites-enabled/*", "/etc/nginx/sites-available/*", "/etc/php/*/fpm/pool.d/*"} {
		files, _ := filepath.Glob(pattern)
		for _, f := range files {
			if strings.Contains(filepath.Base(f), "layte-") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			sum := sha256.Sum256(b)
			out[f] = hex.EncodeToString(sum[:])
		}
	}
	return out
}

func get(t *testing.T, host string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://127.0.0.1/", nil)
	req.Host = host
	client := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.Status + "\n" + string(b)
}

// status is the status code of a path on a site ("200").
func status(t *testing.T, host, path string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://127.0.0.1"+path, nil)
	req.Host = host
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return strconv.Itoa(resp.StatusCode)
}

func nginxTestOK(t *testing.T) {
	t.Helper()
	if out, err := exec.Command("/usr/sbin/nginx", "-t").CombinedOutput(); err != nil {
		t.Fatalf("nginx -t: %s", out)
	}
}

func phpVersions(t *testing.T) []string {
	dirs, _ := filepath.Glob("/etc/php/*/fpm")
	var out []string
	for _, d := range dirs {
		out = append(out, filepath.Base(filepath.Dir(d)))
	}
	if len(out) == 0 {
		t.Skip("no PHP-FPM installed in the VM")
	}
	return out
}

func TestWordPressSiteLifecycle(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	before := foreignChecksums(t)
	versions := phpVersions(t)

	jobID, siteID, err := e.svc.Create(ctx, e.actor, sites.CreateRequest{
		Domain: domain, PHPVersion: versions[len(versions)-1],
		WordPress: &sites.WordPressFields{Title: "Integration", AdminUser: "itadmin", AdminEmail: "it@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.wait(t, jobID)
	nginxTestOK(t)

	if body := get(t, domain); !strings.Contains(body, "wp-") && !strings.Contains(body, "WordPress") {
		t.Errorf("site doesn't serve WordPress:\n%.500s", body)
	}
	if _, err := os.Stat("/home/layteittest/" + domain + "/public/wp-config.php"); err != nil {
		t.Error(err)
	}

	site, _ := e.st.SiteByID(ctx, siteID)

	// Cron: a job lands in /etc/cron.d, running as the site user.
	if _, err := e.svc.AddCron(ctx, e.actor, site, "*/5 * * * *", "echo layte-it"); err != nil {
		t.Fatal(err)
	}
	cronFile, err := os.ReadFile("/etc/cron.d/layte-layte-it_test")
	if err != nil || !strings.Contains(string(cronFile), "*/5 * * * * layteittest cd ") {
		t.Errorf("cron file: %v\n%s", err, cronFile)
	}

	// File manager: writes go through `layte fsop` as the site user.
	ag := &agent.Client{SocketPath: agentSocket()}
	fsp := actions.FSParams{Domain: domain, Username: "layteittest", Op: "write", Path: "public/it.txt", Chunk: []byte("hello"), Final: true}
	if err := ag.Call(ctx, "fs.write", e.actor, actions.FSWriteParams(fsp), nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat("/home/layteittest/" + domain + "/public/it.txt"); err != nil {
		t.Error(err)
	} else if owner, _ := system.Owner(fi); owner.UID == 0 {
		t.Error("file manager wrote a file as root")
	}
	fsp.Op, fsp.Path, fsp.Chunk = "list", "../..", nil
	if err := ag.Call(ctx, "fs.read", e.actor, actions.FSReadParams(fsp), nil); err == nil {
		t.Error("file manager escaped the site folder")
	}

	// Databases: create a standalone one, list it, drop it.
	if _, err := e.svc.CreateDatabase(ctx, e.actor, "layteit_extra", 0, nil); err != nil {
		t.Fatal(err)
	}
	_, dbs, err := e.svc.ListDatabases(ctx, e.actor)
	if err != nil || !slices.ContainsFunc(dbs, func(d sites.DatabaseView) bool { return d.Name == "layteit_extra" && d.Managed }) {
		t.Errorf("database not listed: %v %v", err, dbs)
	}
	if err := e.svc.DropDatabase(ctx, e.actor, "layteit_extra", "layteit_extra"); err != nil {
		t.Error(err)
	}

	t.Run("one-click WP-Admin", func(t *testing.T) {
		testWPLogin(t, e, site)
	})

	// The object cache with the page cache on (as on a real blog): the page
	// cache answers "/" without PHP, so Layte's checks must bypass it.
	t.Run("page cache", func(t *testing.T) {
		jobID, err := e.svc.SetPageCache(ctx, e.actor, site, pagecache.Settings{Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		e.wait(t, jobID)
		// nginx's reload finishes shortly after systemctl returns: retry.
		var resp *http.Response
		for i := 0; i < 25; i++ {
			req, _ := http.NewRequest("GET", "http://127.0.0.1/", nil)
			req.Host = domain
			if resp, err = http.DefaultClient.Do(req); err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.Header.Get("X-Layte-Cache") == "HIT" {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if h := resp.Header.Get("X-Layte-Cache"); h != "HIT" {
			var lines []string
			for _, f := range []string{"/etc/nginx/sites-available/layte-" + domain + ".conf", "/etc/nginx/conf.d/layte-" + domain + ".conf"} {
				b, _ := os.ReadFile(f)
				for _, l := range strings.Split(string(b), "\n") {
					if strings.Contains(l, "fastcgi_cache") || strings.Contains(l, "X-Layte") || strings.Contains(l, "skip_cache") {
						lines = append(lines, f+": "+strings.TrimSpace(l))
					}
				}
			}
			t.Errorf("page cache not serving: X-Layte-Cache %q (%s, final URL %s, headers %v)\n%s", h, resp.Status, resp.Request.URL, resp.Header, strings.Join(lines, "\n"))
		}
	})
	site, _ = e.st.SiteByID(ctx, siteID)
	t.Run("object cache", func(t *testing.T) {
		testObjectCache(t, e, site)
	})
	site, _ = e.st.SiteByID(ctx, siteID)

	if len(versions) > 1 {
		t.Run("switch PHP", func(t *testing.T) {
			testSwitchPHP(t, e, site, versions[0])
		})
		site, _ = e.st.SiteByID(ctx, siteID)
	}

	delJob, err := e.svc.Delete(ctx, e.actor, site, sites.DeleteRequest{ConfirmDomain: domain, RemoveFiles: true, DropDB: true})
	if err != nil {
		t.Fatal(err)
	}
	e.wait(t, delJob)
	nginxTestOK(t)
	if _, err := os.Stat("/etc/cron.d/layte-layte-it_test"); !os.IsNotExist(err) {
		t.Error("cron file still exists")
	}
	if o, _ := exec.Command("systemctl", "is-active", "layte-redis@layteittest.service").Output(); strings.TrimSpace(string(o)) == "active" {
		t.Error("the site's Redis still runs after deleting the site")
	}
	if _, err := os.Stat("/home/layteittest"); !os.IsNotExist(err) {
		t.Error("home directory still exists")
	}
	if out, _ := exec.Command("/usr/bin/id", "layteittest").CombinedOutput(); !strings.Contains(string(out), "no such user") {
		t.Errorf("user still exists: %s", out)
	}
	if out, _ := exec.Command("/usr/bin/mysql", "--batch", "-e", "SHOW DATABASES LIKE 'layteittest'").CombinedOutput(); strings.Contains(string(out), "layteittest") {
		t.Error("database still exists")
	}

	after := foreignChecksums(t)
	for f, sum := range before {
		if after[f] != sum {
			t.Errorf("foreign config changed: %s", f)
		}
	}
}

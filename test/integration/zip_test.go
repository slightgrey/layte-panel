//go:build integration

package integration

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/sites"
)

// Reading a site for a .zip download through the real agent and helper: all
// of it arrives, as the site's user, and links and other users' files don't.
func TestPackSite(t *testing.T) {
	const domain = "zip-it.test"
	e := setup(t)
	ctx := context.Background()
	versions := phpVersions(t)
	site := newSite(t, e, sites.CreateRequest{Domain: domain, PHPVersion: versions[len(versions)-1]})
	dir := "/home/" + site.SystemUser + "/" + domain + "/public"
	asUser := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command("runuser", append([]string{"-u", site.SystemUser, "--", name}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	asUser("mkdir", "-p", dir+"/many", dir+"/big")
	const count, size = 5000, 60 << 20
	asUser("split", "-n", fmt.Sprint(count), "-a", "4", "/usr/local/bin/layte", dir+"/many/f")
	big := make([]byte, size)
	rand.Read(big)
	if err := os.WriteFile("/tmp/zip-it.bin", big, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove("/tmp/zip-it.bin")
	asUser("cp", "/tmp/zip-it.bin", dir+"/big/video.mp4")
	asUser("ln", "-s", "/etc/passwd", dir+"/link")
	if err := os.WriteFile(dir+"/secret.txt", []byte("root's"), 0o600); err != nil { // root's file
		t.Fatal(err)
	}

	read := func(names ...string) (files int, bytes int64, skipped []string) {
		t.Helper()
		start, batches := time.Now(), 0
		p := actions.FSReadParams{Domain: domain, Username: site.SystemUser, Op: "pack", Path: "public", Names: names}
		for {
			var out fileops.Response
			if err := e.svc.Agent.Call(ctx, "fs.read", e.actor, p, &out); err != nil {
				t.Fatal(err)
			}
			batches++
			for _, part := range out.Parts {
				if !part.Dir && part.Offset == 0 {
					files++
				}
				bytes += int64(len(part.Data))
			}
			skipped = append(skipped, out.Skipped...)
			if out.Next == nil {
				break
			}
			p.From = out.Next
		}
		took := time.Since(start)
		t.Logf("%v: %d files, %d MB in %v (%d batches, %.0f MB/s)", names, files, bytes>>20, took.Round(time.Millisecond), batches, float64(bytes)/1e6/took.Seconds())
		return files, bytes, skipped
	}
	if files, _, _ := read("many"); files != count {
		t.Errorf("%d of %d files", files, count)
	}
	if _, n, _ := read("big"); n != size {
		t.Errorf("%d of %d bytes", n, size)
	}
	if _, _, skipped := read(); len(skipped) != 2 || !strings.HasPrefix(skipped[0], "link (") || skipped[1] != "secret.txt (permission denied)" {
		t.Errorf("skipped: %q", skipped)
	}

	// What it took before: one call and one helper process per file or 512 KB.
	start := time.Now()
	names, _ := os.ReadDir(dir + "/many")
	for _, f := range names[:200] {
		var out fileops.Response
		if err := e.svc.Agent.Call(ctx, "fs.read", e.actor, actions.FSReadParams{Domain: domain, Username: site.SystemUser, Op: "read", Path: "public/many/" + f.Name()}, &out); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("one by one: %v a file", (time.Since(start) / 200).Round(100*time.Microsecond))
}

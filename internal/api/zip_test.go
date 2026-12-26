package api

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
	"github.com/slightgrey/layte-panel/internal/fileops"
)

// zipFiles picks names in a folder and downloads them as {name: content}.
func (c *client) zipFiles(t *testing.T, base, path string, names ...string) (map[string]string, http.Header) {
	t.Helper()
	st, body := c.do("POST", base+"/zip", map[string]any{"path": path, "names": names})
	if st != 200 {
		t.Fatalf("prepare: %d %v", st, body)
	}
	resp, data := getPage(t, c, body["url"].(string))
	if resp.StatusCode != 200 {
		t.Fatalf("download: %d %s", resp.StatusCode, data)
	}
	zr, err := zip.NewReader(strings.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc) // checks the CRC too
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		out[f.Name] = string(b)
	}
	// Once only.
	if resp, _ := getPage(t, c, body["url"].(string)); resp.StatusCode != 404 {
		t.Errorf("second download: %d", resp.StatusCode)
	}
	return out, resp.Header
}

func TestZipDownload(t *testing.T) {
	env, c, base := filesSite(t)
	big := bytes.Repeat([]byte("0123456789abcdef"), 5<<20/16+3) // more than two batches
	for _, dir := range []string{"public/img", "public/empty"} {
		c.do("POST", base+"/mkdir", map[string]string{"path": dir})
	}
	c.upload(t, base+"/upload?path=public", map[string][]byte{"big.log": big, "a.txt": []byte("alpha")})
	c.upload(t, base+"/upload?path=public/img", map[string][]byte{"x.jpg": []byte("jpeg"), "none.txt": nil})

	files, h := c.zipFiles(t, base, "public", "img", "big.log")
	if want := []string{"big.log", "img/", "img/none.txt", "img/x.jpg"}; !slices.Equal(slices.Sorted(maps.Keys(files)), want) || files["big.log"] != string(big) || files["img/x.jpg"] != "jpeg" {
		t.Errorf("picked: %q", slices.Sorted(maps.Keys(files)))
	}
	if cd := h.Get("Content-Disposition"); cd != "attachment; filename=files.test-public.zip" {
		t.Error(cd)
	}
	if files, h := c.zipFiles(t, base, "public", "img"); len(files) != 3 || !strings.HasSuffix(h.Get("Content-Disposition"), "=img.zip") {
		t.Errorf("one folder: %v %v", files, h)
	}
	// No names: the whole folder.
	if files, _ := c.zipFiles(t, base, "public"); files["a.txt"] != "alpha" || len(files) != 7 { // with index.html
		t.Errorf("all: %q", slices.Sorted(maps.Keys(files)))
	}

	for name, req := range map[string]map[string]any{
		"missing": {"path": "public", "names": []string{"nope"}}, "a path": {"path": "public", "names": []string{"img/x.jpg"}},
		"up": {"path": "public", "names": []string{".."}}, "folder up": {"path": "../..", "names": []string{}}, "no folder": {"path": "nope"},
	} {
		if st, body := c.do("POST", base+"/zip", req); st != 400 {
			t.Errorf("%s: %d %v", name, st, body)
		}
	}

	// A ticket is for the person and the site it was made for.
	_, mine := c.do("POST", base+"/zip", map[string]any{"path": "public"})
	_, b := c.do("POST", "/api/v1/sites", map[string]any{"domain": "other.test", "php_version": "8.3"})
	waitJob(t, c, b["job_id"].(string))
	other := int64(b["site_id"].(float64))
	ticket := mine["url"].(string)[strings.LastIndex(mine["url"].(string), "/"):]
	if resp, _ := getPage(t, c, "/api/v1/sites/"+strconv.FormatInt(other, 10)+"/files/zip"+ticket); resp.StatusCode != 404 {
		t.Errorf("another site: %d", resp.StatusCode)
	}
	id, _ := strconv.ParseInt(strings.Split(base, "/")[4], 10, 64)
	if resp, _ := getPage(t, env.siteUser(t, "client", id), mine["url"].(string)); resp.StatusCode != 404 {
		t.Errorf("another person: %d", resp.StatusCode)
	}
	if resp, _ := getPage(t, c, mine["url"].(string)); resp.StatusCode != 200 {
		t.Errorf("the right one: %d", resp.StatusCode)
	}
}

// Imported sites are read-only, but can be downloaded.
func TestZipImportedSite(t *testing.T) {
	_, c, _ := siteEnv(t)
	_, scan := c.do("POST", "/api/v1/sites/scan", nil)
	for _, x := range scan["sites"].([]any) {
		if s := x.(map[string]any); s["domain"] == "blog.example.com" {
			files, _ := c.zipFiles(t, "/api/v1/sites/"+strconv.Itoa(int(s["id"].(float64)))+"/files", "", "wp-config.php")
			if files["wp-config.php"] == "" {
				t.Errorf("%v", files)
			}
			return
		}
	}
	t.Fatal("no imported site")
}

func TestZipTickets(t *testing.T) {
	z := zipTickets{m: map[string]zipTicket{}}
	now := time.Now()
	id := z.add(zipTicket{siteID: 1, userID: 2}, now)
	if _, ok := z.take(id, 1, 2, now.Add(2*zipTicketTTL)); ok {
		t.Error("an old ticket works")
	}
	z.add(zipTicket{}, now.Add(2*zipTicketTTL))
	if len(z.m) != 1 {
		t.Errorf("%d tickets kept", len(z.m))
	}
}

// cutOffAgent fails when a .zip asks for its second batch.
type cutOffAgent struct{ AgentCaller }

func (a cutOffAgent) Call(ctx context.Context, action string, actor agent.Actor, params, out any) error {
	if p, ok := params.(actions.FSReadParams); ok && p.From != nil {
		return errors.New("gone")
	}
	return a.AgentCaller.Call(ctx, action, actor, params, out)
}

// If reading fails halfway, the browser must see a failed download, not a
// short .zip that looks complete.
func TestZipBrokenOff(t *testing.T) {
	ag, _ := devAgent(t)
	env := newTestEnvWithAgent(t, cutOffAgent{ag})
	c := env.loggedIn(t)
	base := fmt.Sprintf("/api/v1/sites/%d/files", makeSite(t, c, map[string]any{"domain": "files.test", "php_version": "8.3"}))
	c.upload(t, base+"/upload?path=public", map[string][]byte{"big.mp4": bytes.Repeat([]byte("x"), 5<<20)})
	_, body := c.do("POST", base+"/zip", map[string]any{"path": "public"})
	resp, err := c.http.Get(env.srv.URL + body["url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if b, err := io.ReadAll(resp.Body); err == nil || resp.StatusCode != 200 {
		t.Errorf("the broken download looks complete: %d, %d bytes", resp.StatusCode, len(b))
	}
}

func TestWriteZipSkipped(t *testing.T) {
	var buf bytes.Buffer
	err := writeZip(context.Background(), &buf, func(context.Context, *fileops.Cursor) (fileops.Response, error) {
		return fileops.Response{Skipped: []string{"public/storage (a link or special file)"}}, nil
	})
	zr, zerr := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || zerr != nil || len(zr.File) != 1 || zr.File[0].Name != "NOT-INCLUDED.txt" {
		t.Errorf("%v %v %+v", err, zerr, zr)
	}
}

package selfupdate

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func archiveOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(content))}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(content))
	}
	tw.Close()
	gz.Close()
	return b.Bytes()
}

// fakeGitHub serves the given paths; anything else is a 404.
func fakeGitHub(t *testing.T, paths map[string][]byte) GitHub {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := paths[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return GitHub{API: srv.URL, Download: srv.URL, Arch: "amd64", Client: srv.Client()}
}

func TestLatest(t *testing.T) {
	const p = "/repos/slightgrey/layte-panel/releases/latest"
	g := fakeGitHub(t, map[string][]byte{p: []byte(`{"tag_name":"v0.2.0","published_at":"2026-12-27T10:00:00Z","html_url":"https://evil.example/"}`)})
	r, err := g.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "0.2.0" || r.URL != "https://github.com/slightgrey/layte-panel/releases/tag/v0.2.0" || r.PublishedAt.Year() != 2026 {
		t.Errorf("release = %+v", r)
	}
	for _, body := range []string{`{"tag_name":"v0.2.0-rc1"}`, `{"tag_name":"../../x"}`, `{}`, `<html>`} {
		if _, err := fakeGitHub(t, map[string][]byte{p: []byte(body)}).Latest(context.Background()); err == nil {
			t.Errorf("%s: no error", body)
		}
	}
	if _, err := fakeGitHub(t, nil).Latest(context.Background()); err == nil {
		t.Error("404: no error")
	}
}

func TestFetch(t *testing.T) {
	const base = "/slightgrey/layte-panel/releases/download/v0.2.0/"
	const name = "layte_0.2.0_linux_amd64.tar.gz"
	good := archiveOf(t, map[string]string{"README.md": "x", "layte": "the new binary"})
	sum := func(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

	tests := []struct {
		name    string
		archive []byte
		sums    string
		wantErr string
	}{
		{"good", good, sum(good) + "  " + name + "\n", ""},
		{"changed archive", append([]byte{}, append(good, 0)...), sum(good) + "  " + name + "\n", "checksum mismatch"},
		{"no checksum", good, sum(good) + "  layte_0.2.0_linux_arm64.tar.gz\n", "no entry"},
		{"broken checksum", good, "abc  " + name + "\n", "no entry"},
		{"no binary inside", archiveOf(t, map[string]string{"other/layte": "x"}), "", "no layte binary"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.sums == "" {
				tt.sums = sum(tt.archive) + "  " + name + "\n"
			}
			g := fakeGitHub(t, map[string][]byte{base + name: tt.archive, base + "checksums.txt": []byte(tt.sums)})
			dir := t.TempDir()
			bin, err := g.Fetch(context.Background(), "0.2.0", dir)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if _, err := os.Stat(dir + "/layte"); err == nil {
					t.Error("a binary was unpacked anyway")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(bin); string(b) != "the new binary" {
				t.Errorf("binary = %q", b)
			}
		})
	}
	if _, err := fakeGitHub(t, nil).Fetch(context.Background(), "../x", t.TempDir()); err == nil {
		t.Error("bad version accepted")
	}
}

func TestNoDowngradeToHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`{}`)) }))
	defer plain.Close()
	redirect := httptest.NewServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer redirect.Close()
	g := NewGitHub()
	g.API = redirect.URL
	if _, err := g.Latest(context.Background()); err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Errorf("err = %v", err)
	}
}

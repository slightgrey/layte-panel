package fileops

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// zipOf builds an archive; a "link:" name makes a symlink to the content.
func zipOf(t *testing.T, files ...[2]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, f := range files {
		h := &zip.FileHeader{Name: f[0], Method: zip.Deflate}
		if name, ok := strings.CutPrefix(f[0], "link:"); ok {
			h.Name = name
			h.SetMode(fs.ModeSymlink | 0o777)
		}
		fw, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write([]byte(f[1]))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestUnpack(t *testing.T) {
	root := jail(t)
	os.WriteFile(filepath.Join(root, "site.zip"), zipOf(t,
		[2]string{"index.html", "new"}, [2]string{"assets/", ""}, [2]string{"assets/app.js", "js"},
		[2]string{`win\style.css`, "css"}, [2]string{"__MACOSX/._index.html", "x"}, [2]string{"assets/.DS_Store", "x"}), 0o644)
	os.WriteFile(filepath.Join(root, "public", "index.html"), []byte("old"), 0o644)
	r := Do(Request{Op: "unpack", Root: root, Path: "site.zip", To: "public"})
	if r.Error != "" || r.Files != 3 {
		t.Fatalf("%+v", r)
	}
	for name, want := range map[string]string{"index.html": "new", "assets/app.js": "js", "win/style.css": "css", "index.php": "<?php echo 1;\n"} {
		if b, _ := os.ReadFile(filepath.Join(root, "public", name)); string(b) != want {
			t.Errorf("%s = %q, want %q", name, b, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "public", "__MACOSX")); err == nil {
		t.Error("macOS extras were unpacked")
	}
	if r := Do(Request{Op: "unpack", Root: root, Path: "site.zip", To: "public", ReadOnly: true}); r.Error == "" {
		t.Error("unpacked on a read-only site")
	}
}

func TestUnpackRefuses(t *testing.T) {
	ok := [2]string{"ok.txt", "ok"}
	for name, zip := range map[string][]byte{
		"dot dot":     zipOf(t, ok, [2]string{"../evil.txt", "x"}),
		"inner dots":  zipOf(t, ok, [2]string{"a/../../evil.txt", "x"}),
		"windows dot": zipOf(t, ok, [2]string{`..\evil.txt`, "x"}),
		"absolute":    zipOf(t, ok, [2]string{"/etc/evil", "x"}),
		"drive":       zipOf(t, ok, [2]string{`C:\evil`, "x"}),
		"symlink":     zipOf(t, ok, [2]string{"link:etc", "/etc"}),
		"not a zip":   []byte("hello"),
	} {
		root := jail(t)
		os.WriteFile(filepath.Join(root, "x.zip"), zip, 0o644)
		if r := Do(Request{Op: "unpack", Root: root, Path: "x.zip", To: "out"}); r.Error == "" {
			t.Errorf("%s: unpacked", name)
		}
		if _, err := os.Stat(filepath.Join(root, "out")); err == nil {
			t.Errorf("%s: files were written before the archive was refused", name)
		}
	}
	root := jail(t)
	os.WriteFile(filepath.Join(root, "x.zip"), zipOf(t, ok), 0o644)
	if r := Do(Request{Op: "unpack", Root: root, Path: "x.zip", To: "../out"}); r.Error == "" {
		t.Error("unpacked outside the site folder")
	}
}

func TestUnpackLimits(t *testing.T) {
	big := zipOf(t, [2]string{"a.txt", strings.Repeat("a", 1000)}, [2]string{"b.txt", strings.Repeat("b", 1000)})
	// The same archive claiming that its files are tiny: a zip bomb's trick.
	// The sizes are in the central directory, right before each name.
	liar := bytes.Clone(big)
	for _, sig := range []string{"PK\x01\x02"} {
		for i := bytes.Index(liar, []byte(sig)); i >= 0; {
			copy(liar[i+24:i+28], []byte{1, 0, 0, 0})
			next := bytes.Index(liar[i+4:], []byte(sig))
			if next < 0 {
				break
			}
			i += 4 + next
		}
	}
	for name, tt := range map[string]struct {
		zip   []byte
		limit unpackLimits
	}{
		"too many files": {big, unpackLimits{files: 1, bytes: 1 << 20}},
		"too large":      {big, unpackLimits{files: 10, bytes: 1500}},
		"lies about it":  {liar, unpackLimits{files: 10, bytes: 500}},
	} {
		dir := jail(t)
		os.WriteFile(filepath.Join(dir, "x.zip"), tt.zip, 0o644)
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		_, err = unpack(root, "x.zip", "out", tt.limit)
		root.Close()
		if err == nil {
			t.Errorf("%s: unpacked", name)
		}
		for _, f := range []string{"a.txt", "b.txt"} {
			if fi, err := os.Stat(filepath.Join(dir, "out", f)); err == nil && fi.Size() > 500 {
				t.Errorf("%s: %s was kept", name, f)
			}
		}
	}
}

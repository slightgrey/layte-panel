package fileops

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSwap(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(root, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	is := func(name, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, name))
		if got := string(b); got != want {
			t.Errorf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	write("app/a.php", "old")
	write("app/gone.php", "old")
	write(".env", "live")
	write("mine.txt", "mine")
	write("releases/new/app/a.php", "new")
	write("releases/new/lang/en.php", "new")
	write("releases/new/.env", "copy")
	req := Request{Op: "swap", Root: root, Path: "releases/new", To: "releases/old", Keep: []string{".env", "releases"}}

	// Something in the way of the second rename: the first is undone.
	write("releases/old/app/x", "")
	if r := Do(req); r.Error == "" {
		t.Fatal("overwrote a folder")
	}
	is("app/a.php", "old")
	os.RemoveAll(filepath.Join(root, "releases/old"))

	r := Do(req)
	if r.Error != "" || len(r.Entries) != 1 || r.Entries[0].Name != "lang" {
		t.Fatalf("%+v", r)
	}
	is("app/a.php", "new")
	is("app/gone.php", "")
	is("lang/en.php", "new")
	is(".env", "live")
	is("mine.txt", "mine")
	is("releases/old/app/a.php", "old")
	is("releases/new/.env", "copy")

	for _, bad := range []Request{
		{Op: "swap", Root: root, Path: "../x", To: "y"}, {Op: "swap", Root: root, Path: "x", To: "../y"},
		{Op: "swap", Root: root, Path: ".", To: "y"}, {Op: "swap", Root: root, Path: "releases/new", To: "."},
		{Op: "swap", Root: root, Path: "releases/new", To: "y", ReadOnly: true},
	} {
		if r := Do(bad); r.Error == "" {
			t.Errorf("%+v allowed", bad)
		}
	}
}

package fileops

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// packAll follows the batches to the end and returns every folder and file
// with its content, in order.
func packAll(t *testing.T, root *os.Root, p string, names []string, maxBytes, maxParts int) (items, skipped []string) {
	t.Helper()
	var from *Cursor
	for range 10_000 {
		res, err := pack(root, p, names, from, maxBytes, maxParts)
		if err != nil {
			t.Fatal(err)
		}
		size := 0
		for _, part := range res.Parts {
			size += len(part.Data)
			switch {
			case part.Dir:
				items = append(items, part.Name+"/")
			case part.Offset == 0:
				items = append(items, part.Name+"="+string(part.Data))
			default: // the next piece of the last one
				last := items[len(items)-1]
				if !strings.HasPrefix(last, part.Name+"=") || len(last)-len(part.Name)-1 != int(part.Offset) {
					t.Fatalf("piece of %s at %d follows %q", part.Name, part.Offset, last)
				}
				items[len(items)-1] += string(part.Data)
			}
		}
		if size > maxBytes || len(res.Parts) > maxParts {
			t.Fatalf("batch of %d bytes, %d parts", size, len(res.Parts))
		}
		skipped = append(skipped, res.Skipped...)
		if res.Next == nil {
			return items, skipped
		}
		from = res.Next
	}
	t.Fatal("no end")
	return nil, nil
}

func TestPack(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"site/a.txt": "alpha", "site/a/deep/er/x.txt": "xxxxxxxxxxxxxxxxxxxxxxxxx", "site/a/b.txt": "", "site/a-b.txt": "dash", "site/z.txt": "omega",
		"site/ü ñ.txt": "names", "outside.txt": "no", "site/" + uploadPrefix + "half": "no",
	} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "site/empty"), 0o755)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	all := []string{"a/", "a/b.txt=", "a/deep/", "a/deep/er/", "a/deep/er/x.txt=xxxxxxxxxxxxxxxxxxxxxxxxx", "a-b.txt=dash", "a.txt=alpha", "empty/", "z.txt=omega", "ü ñ.txt=names"}
	for _, tt := range []struct {
		names []string
		want  []string
	}{
		{nil, all},
		{[]string{"z.txt", "a", "z.txt"}, append(slices.Clone(all[:5]), "z.txt=omega")},
		{[]string{"a.txt"}, []string{"a.txt=alpha"}},
	} {
		// However small the batches are, the result is the same.
		for _, limit := range [][2]int{{1 << 20, 1000}, {1, 1000}, {4, 2}, {7, 1}, {1000, 3}} {
			if got, skipped := packAll(t, root, "site", tt.names, limit[0], limit[1]); !slices.Equal(got, tt.want) || len(skipped) != 0 {
				t.Errorf("%v, limits %v:\n got %q\nwant %q\nskipped %q", tt.names, limit, got, tt.want, skipped)
			}
		}
	}

	// Refused: anything but a plain name in that folder.
	for _, names := range [][]string{{".."}, {"."}, {""}, {"a/b.txt"}, {"../outside.txt"}, {"a\x00"}, {"missing"}, make([]string, MaxPackNames+1)} {
		if _, err := pack(root, "site", names, nil, 100, 100); err == nil {
			t.Errorf("%.40q accepted", names)
		}
	}
	for _, from := range []Cursor{{Name: "../outside.txt"}, {Name: ""}, {Name: "a.txt", Offset: -1}} {
		if _, err := pack(root, "site", nil, &from, 100, 100); err == nil {
			t.Errorf("from %+v accepted", from)
		}
	}

	// Files that vanish or shrink between two batches don't stop it.
	res, err := pack(root, "site", []string{"a.txt", "z.txt"}, nil, 3, 100)
	if err != nil || res.Next == nil || *res.Next != (Cursor{"a.txt", 3}) {
		t.Fatalf("%+v %v", res.Next, err)
	}
	for _, change := range []func() error{
		func() error { return os.WriteFile(filepath.Join(dir, "site/a.txt"), []byte("a"), 0o644) },
		func() error { return os.Remove(filepath.Join(dir, "site/a.txt")) },
	} {
		if err := change(); err != nil {
			t.Fatal(err)
		}
		after, err := pack(root, "site", []string{"a.txt", "z.txt"}, res.Next, 100, 100)
		if err != nil || len(after.Skipped) != 1 || len(after.Parts) != 1 || string(after.Parts[0].Data) != "omega" {
			t.Errorf("after a change: %+v %v", after, err)
		}
	}

	if err := os.Symlink("../outside.txt", filepath.Join(dir, "site/link")); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if got, skipped := packAll(t, root, "site", []string{"link", "z.txt"}, 100, 100); fmt.Sprint(got) != "[z.txt=omega]" || len(skipped) != 1 {
		t.Errorf("link: %q, skipped %q", got, skipped)
	}
}

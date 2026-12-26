package fileops

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// Packing reads whole folders for a .zip download. One call returns as much
// as fits in a batch, and Next: where the following call goes on. The panel
// makes the .zip from the parts while it is being downloaded, so nothing is
// written on the server.

// Limits of one batch.
const (
	packBytes = 2 << 20
	packParts = 2000
	// MaxPackNames is how many names one request may pick.
	MaxPackNames = 5000
)

// Part is a folder, a file, or the next piece of a large file.
type Part struct {
	Name    string    `json:"name"` // relative to the packed folder
	Dir     bool      `json:"dir,omitempty"`
	ModTime time.Time `json:"mtime"`
	Offset  int64     `json:"offset,omitempty"`
	Data    []byte    `json:"data,omitempty"`
}

// Cursor is the item (and the position in it) a batch starts with.
type Cursor struct {
	Name   string `json:"name"`
	Offset int64  `json:"offset,omitempty"`
}

// ValidNames checks names picked in one folder: plain names, no paths.
func ValidNames(names []string) error {
	if len(names) > MaxPackNames {
		return fmt.Errorf("pick at most %d items, or the whole folder", MaxPackNames)
	}
	for _, n := range names {
		if n == "" || n == "." || n == ".." || len(n) > 255 || strings.ContainsAny(n, "/\x00") {
			return errors.New("invalid name")
		}
	}
	return nil
}

type packer struct {
	root     *os.Root
	base     string
	from     Cursor
	left     int
	out      Response
	fullAt   *Cursor
	maxParts int
}

// pack reads the names in the folder p (none: everything in it), starting at
// from. Items are always visited in the same order, by name.
func pack(root *os.Root, p string, names []string, from *Cursor, maxBytes, maxParts int) (Response, error) {
	if err := ValidNames(names); err != nil {
		return Response{}, err
	}
	k := packer{root: root, base: p, left: maxBytes, maxParts: maxParts}
	if from != nil {
		clean, err := CleanPath(from.Name)
		if err != nil || clean == "." || from.Offset < 0 {
			return Response{}, errors.New("invalid position")
		}
		k.from = Cursor{Name: clean, Offset: from.Offset}
	}
	if len(names) == 0 {
		var err error
		if names, err = k.names("."); err != nil {
			return Response{}, err
		}
	} else {
		names = slices.Compact(slices.Sorted(slices.Values(names)))
		if from == nil { // later, a file may be gone; that isn't an error any more
			for _, n := range names {
				if _, err := root.Lstat(path.Join(p, n)); err != nil {
					return Response{}, fmt.Errorf("%s: %w", n, err)
				}
			}
		}
	}
	var after []string
	if k.from.Name != "" {
		after = strings.Split(k.from.Name, "/")
	}
	k.walk("", names, after)
	k.out.Next = k.fullAt
	return k.out, nil
}

// names lists a folder in order.
func (k *packer) names(rel string) ([]string, error) {
	f, err := k.root.Open(path.Join(k.base, rel))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	slices.Sort(names)
	return names, err
}

// walk adds the items called names in the folder rel. If after isn't empty,
// earlier batches have everything before that path.
func (k *packer) walk(rel string, names, after []string) {
	for _, n := range names {
		var rest []string
		resumed := false // the folder itself is in an earlier batch
		if len(after) > 0 {
			if n < after[0] {
				continue
			}
			if n == after[0] {
				rest = after[1:]
				resumed = len(rest) > 0
			}
		}
		k.add(path.Join(rel, n), rest, resumed)
		if k.fullAt != nil {
			return
		}
	}
}

func (k *packer) add(name string, after []string, resumed bool) {
	if strings.HasPrefix(path.Base(name), uploadPrefix) {
		return // unfinished upload
	}
	if !resumed && (k.left <= 0 || len(k.out.Parts)+len(k.out.Skipped) >= k.maxParts) {
		k.fullAt = &Cursor{Name: name}
		return
	}
	var offset int64
	if name == k.from.Name {
		offset = k.from.Offset
	}
	skip := func(why string) { k.out.Skipped = append(k.out.Skipped, name+" ("+why+")") }
	fi, err := k.root.Lstat(path.Join(k.base, name))
	if err != nil {
		skip(friendly(err))
		return
	}
	switch {
	case fi.IsDir():
		names, err := k.names(name)
		if err != nil {
			skip(friendly(err))
			return
		}
		if !resumed {
			k.out.Parts = append(k.out.Parts, Part{Name: name, Dir: true, ModTime: fi.ModTime().UTC()})
		}
		k.walk(name, names, after)
	case fi.Mode().IsRegular():
		f, err := k.root.Open(path.Join(k.base, name))
		if err != nil {
			skip(friendly(err))
			return
		}
		defer f.Close()
		// At most what is left of the batch; a small file gets a small buffer.
		buf := make([]byte, max(0, min(int64(k.left), fi.Size()-offset)))
		n, err := f.ReadAt(buf, offset)
		if err != nil && !errors.Is(err, io.EOF) {
			skip(friendly(err))
			return
		}
		if n == 0 && offset > 0 {
			skip("it changed while it was being read, so only its first part is here")
			return
		}
		k.left -= n
		k.out.Parts = append(k.out.Parts, Part{Name: name, ModTime: fi.ModTime().UTC(), Offset: offset, Data: buf[:n]})
		if next := offset + int64(n); n > 0 && next < fi.Size() {
			k.fullAt = &Cursor{Name: name, Offset: next}
		}
	default:
		skip("a link or special file")
	}
}

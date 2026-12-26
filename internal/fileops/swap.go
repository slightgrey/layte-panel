package fileops

import (
	"fmt"
	"os"
	"path"
	"slices"
)

// swap moves everything in the folder from to the top of the jail, and what
// was there under the same names to the folder aside. Names in keep are left
// alone on both sides. These are only renames, so it takes a moment even for
// a large project. If one fails, all are undone.
//
// The answer lists what came in without replacing anything.
func swap(root *os.Root, from, aside string, keep []string) (Response, error) {
	if from == "." || aside == "." {
		return Response{}, fmt.Errorf("invalid swap")
	}
	in, err := list(root, from)
	if err != nil {
		return Response{}, err
	}
	if err := root.MkdirAll(aside, 0o755); err != nil {
		return Response{}, err
	}
	type move struct{ from, to string }
	var done []move
	rename := func(a, b string) error {
		if _, err := root.Lstat(b); err == nil {
			return fmt.Errorf("%s already exists", b)
		}
		if err := root.Rename(a, b); err != nil {
			return err
		}
		done = append(done, move{a, b})
		return nil
	}
	var added []Entry
	for _, e := range in.Entries {
		if slices.Contains(keep, e.Name) {
			continue
		}
		if _, lerr := root.Lstat(e.Name); lerr == nil {
			err = rename(e.Name, path.Join(aside, e.Name))
		} else {
			added = append(added, e)
		}
		if err == nil {
			err = rename(path.Join(from, e.Name), e.Name)
		}
		if err != nil {
			for _, m := range slices.Backward(done) {
				if back := root.Rename(m.to, m.from); back != nil {
					return Response{}, fmt.Errorf("%w (and %s couldn't be put back: %v)", err, m.from, back)
				}
			}
			return Response{}, err
		}
	}
	return Response{Entries: added}, nil
}

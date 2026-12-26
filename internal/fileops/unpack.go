package fileops

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// unpackLimits protect the server from archives made to fill its disk.
type unpackLimits struct {
	files int
	bytes int64
}

var defaultUnpackLimits = unpackLimits{files: 100_000, bytes: 2 << 30}

// unpack extracts the .zip at p into the folder to. Everything is checked
// before the first file is written; existing files are replaced. The sizes
// in the archive are only claims, so the real bytes are counted as well.
func unpack(root *os.Root, p, to string, limit unpackLimits) (Response, error) {
	f, err := root.Open(p)
	if err != nil {
		return Response{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Response{}, err
	}
	if !fi.Mode().IsRegular() {
		return Response{}, errors.New("not a regular file")
	}
	zr, err := zip.NewReader(f, fi.Size())
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // names are checked below
		return Response{}, errors.New("this isn't a .zip file Layte Panel can read")
	}

	type item struct {
		f    *zip.File
		name string
	}
	var items []item
	var total uint64
	for _, zf := range zr.File {
		name := strings.ReplaceAll(zf.Name, `\`, "/") // some Windows tools
		if strings.HasPrefix(name, "__MACOSX/") || path.Base(name) == ".DS_Store" {
			continue // macOS extras
		}
		if strings.HasPrefix(name, "/") || strings.Contains(name, ":") {
			return Response{}, fmt.Errorf("refused: %q in the archive is not a normal file name", zf.Name)
		}
		clean, err := CleanPath(name)
		if err != nil {
			return Response{}, fmt.Errorf("refused: %q in the archive: %w", zf.Name, err)
		}
		if m := zf.Mode(); !m.IsRegular() && !m.IsDir() {
			return Response{}, fmt.Errorf("refused: %q in the archive is a link or special file", zf.Name)
		}
		if clean == "." {
			continue
		}
		total += zf.UncompressedSize64
		if len(items) >= limit.files || total > uint64(limit.bytes) {
			return Response{}, fmt.Errorf("refused: the archive is too large (at most %d files and %d MB unpacked)", limit.files, limit.bytes>>20)
		}
		items = append(items, item{zf, clean})
	}

	var out Response
	for _, it := range items {
		target := path.Join(to, it.name)
		if it.f.Mode().IsDir() || strings.HasSuffix(it.f.Name, `\`) {
			if err := root.MkdirAll(target, 0o755); err != nil {
				return out, fmt.Errorf("%s: %s", it.name, friendly(err))
			}
			continue
		}
		n, err := unpackFile(root, it.f, target, limit.bytes-out.Size)
		if err != nil {
			return out, fmt.Errorf("%s: %s (%d files were unpacked before it)", it.name, friendly(err), out.Files)
		}
		out.Size += n
		out.Files++
	}
	return out, nil
}

func unpackFile(root *os.Root, zf *zip.File, target string, left int64) (int64, error) {
	if err := root.MkdirAll(path.Dir(target), 0o755); err != nil {
		return 0, err
	}
	src, err := zf.Open()
	if err != nil {
		return 0, err
	}
	defer src.Close()
	perm := fs.FileMode(0o644)
	if zf.Mode()&0o100 != 0 {
		perm = 0o755
	}
	// Written next to the target and renamed, so a file in use is replaced
	// in one go (and a symlink there is replaced, not followed).
	tmp := path.Join(path.Dir(target), uploadPrefix+path.Base(target))
	root.Remove(tmp)
	dst, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(dst, io.LimitReader(src, left+1))
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > left {
		err = errors.New("the archive unpacks to more than it says; refused")
	}
	if err == nil {
		err = root.Rename(tmp, target)
	}
	if err != nil {
		root.Remove(tmp)
		return 0, err
	}
	return n, nil
}

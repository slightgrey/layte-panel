package actions

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/slightgrey/layte-panel/internal/system"
)

// Node.js for sites. Layte installs its own copies, one folder per version,
// and never touches a Node.js that is already on the server (from apt, nvm,
// …): other programs may depend on it.

// nodeRoot holds one folder per installed version ("24.24.0").
const nodeRoot = "/usr/local/lib/layte/node"

// NodeRelease is the release Layte installs for one Node.js line.
type NodeRelease struct {
	Major   string // "24"
	Version string // "24.24.0"
	EOL     string // end of the line's security updates
	sums    map[string]string
}

// nodeReleases are the supported (LTS) lines, newest first, each pinned to
// one release and its SHA-256. To update a line: take the sums of the
// linux-x64 and linux-arm64 .tar.gz from
// https://nodejs.org/dist/v<version>/SHASUMS256.txt.
var nodeReleases = []NodeRelease{
	{Major: "26", Version: "26.15.1", EOL: "2029-04-30", sums: map[string]string{
		"amd64": "1866b4e5a0116e006cdffd40c32980429760613406df18fa5e8900efd0a662cd",
		"arm64": "445cbe20f8dd106dabd470c81bcb0f7758684dac81dc2b68dffcb8af6de927b5"}},
	{Major: "24", Version: "24.24.0", EOL: "2028-04-30", sums: map[string]string{
		"amd64": "dde10a3a9dc4b3a942ecd0aef322dd9ed3ad869eebe7988cfba8101efd6ea937",
		"arm64": "b6f6681e3560e4d61ffbcd6686e25640624276f4b6b28015647bbeee0fb9a5a8"}},
	{Major: "22", Version: "22.24.0", EOL: "2027-04-30", sums: map[string]string{
		"amd64": "041b90ba23e6cdf953295aa9eb437e4eba1e161eb492d52b63c1860ae428a463",
		"arm64": "c43161714546e5d65752727747aa2cec49248b03429bc26d406a8c1b097cee85"}},
}

// nodeRelease finds the release for a line like "24".
func nodeRelease(major string) (NodeRelease, error) {
	i := slices.IndexFunc(nodeReleases, func(r NodeRelease) bool { return r.Major == major })
	if i < 0 {
		return NodeRelease{}, fmt.Errorf("Node.js %q isn't one Layte Panel offers", major)
	}
	return nodeReleases[i], nil
}

func nodeDir(version string) string { return nodeRoot + "/" + version }
func nodeBin(version string) string { return nodeDir(version) + "/bin/node" }
func npmCLI(version string) string {
	return nodeDir(version) + "/lib/node_modules/npm/bin/npm-cli.js"
}

// NodeInstaller puts a Node.js release in nodeDir (nothing to do if it's there).
type NodeInstaller interface {
	Ensure(ctx context.Context, r NodeRelease) error
}

// nodeMu: installing, and removing versions no app uses any more, must not
// overlap (a new app's version could go while its service is being written).
var nodeMu sync.Mutex

// nodeDownload is the real installer: nodejs.org's archive, checked against
// the pinned SHA-256 before anything in it is unpacked.
type nodeDownload struct {
	dir     string // nodeRoot
	baseURL string // https://nodejs.org/dist
	arch    string // GOARCH
	client  *http.Client
}

func newNodeDownload() nodeDownload {
	return nodeDownload{dir: nodeRoot, baseURL: "https://nodejs.org/dist", arch: runtime.GOARCH, client: &http.Client{Timeout: 9 * time.Minute}}
}

// Bounds for the archive (a release is about 60 MB, 200 MB unpacked).
const (
	maxNodeArchive  = 200 << 20
	maxNodeUnpacked = 600 << 20
)

func (n nodeDownload) Ensure(ctx context.Context, r NodeRelease) error {
	target := filepath.Join(n.dir, r.Version)
	if _, err := os.Stat(filepath.Join(target, "bin", "node")); err == nil {
		return nil
	}
	want, ok := r.sums[n.arch]
	if !ok {
		return fmt.Errorf("Node.js isn't available for %s", n.arch)
	}
	if err := os.MkdirAll(n.dir, 0o755); err != nil {
		return err
	}
	// Built in a temp folder and renamed at the end, so a version folder is
	// always complete.
	tmp, err := os.MkdirTemp(n.dir, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	name := "node-v" + r.Version + "-linux-" + map[string]string{"amd64": "x64", "arm64": "arm64"}[n.arch]
	archive := filepath.Join(tmp, "node.tar.gz")
	if err := n.fetch(ctx, n.baseURL+"/v"+r.Version+"/"+name+".tar.gz", archive, want); err != nil {
		return err
	}
	unpacked := filepath.Join(tmp, "node")
	if err := os.Mkdir(unpacked, 0o755); err != nil {
		return err
	}
	if err := unpackNode(archive, name, unpacked); err != nil {
		return fmt.Errorf("unpack Node.js %s: %w", r.Version, err)
	}
	return os.Rename(unpacked, target)
}

// fetch downloads to a file and checks its SHA-256.
func (n nodeDownload) fetch(ctx context.Context, url, file, want string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "layte-panel")
	resp, err := n.client.Do(req)
	if err != nil {
		return fmt.Errorf("download Node.js: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download Node.js: HTTP %d", resp.StatusCode)
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	// MultiWriter sends every block to the file and the hash at once, so the
	// archive never sits in memory.
	if _, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxNodeArchive)); err != nil {
		return fmt.Errorf("download Node.js: %w", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return errors.New("Node.js checksum mismatch; refusing to use it")
	}
	return f.Close()
}

// unpackNode extracts node and npm (not the headers and manuals) into dir.
func unpackNode(archive, top, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir) // nothing can land outside it
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(io.LimitReader(gz, maxNodeUnpacked))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name, ok := strings.CutPrefix(path.Clean(h.Name), top+"/")
		if !ok || strings.HasPrefix(name, "include/") || strings.HasPrefix(name, "share/") {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(name, 0o755)
		case tar.TypeSymlink: // bin/npm → ../lib/node_modules/npm/bin/npm-cli.js
			if err = root.MkdirAll(path.Dir(name), 0o755); err == nil {
				err = root.Symlink(h.Linkname, name)
			}
		case tar.TypeReg:
			if err = root.MkdirAll(path.Dir(name), 0o755); err == nil {
				err = writeNodeFile(root, name, tr, fs.FileMode(h.Mode)&0o755|0o644)
			}
		}
		if err != nil {
			return err
		}
	}
	if _, err := root.Stat("bin/node"); err != nil {
		return errors.New("the archive has no bin/node")
	}
	return nil
}

func writeNodeFile(root *os.Root, name string, src io.Reader, perm fs.FileMode) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, src); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// devNode is the dev/test stand-in: no download, stub files.
type devNode struct{ fs system.FS }

func (n devNode) Ensure(_ context.Context, r NodeRelease) error {
	for _, f := range []string{nodeBin(r.Version), npmCLI(r.Version)} {
		if err := n.fs.MkdirAll(path.Dir(f), 0o755); err != nil {
			return err
		}
		if err := n.fs.WriteFileAtomic(f, []byte("// dev stub\n"), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// pruneNode removes the versions no app's service uses, except those Layte
// currently offers (they'd be downloaded again soon). Callers hold nodeMu.
func (d Deps) pruneNode() {
	dirs, _ := d.FS.Glob(nodeRoot + "/*")
	units, _ := d.FS.Glob(systemdUnitDir + "/" + appUnitPrefix + "*.service")
	var used strings.Builder
	for _, u := range units {
		b, err := d.FS.ReadFile(u)
		if err != nil {
			return // can't tell what is in use
		}
		used.Write(b)
	}
	for _, dir := range dirs {
		current := slices.ContainsFunc(nodeReleases, func(r NodeRelease) bool { return r.Version == path.Base(dir) })
		if !current && !strings.Contains(used.String(), dir+"/") {
			d.FS.RemoveAll(dir)
		}
	}
}

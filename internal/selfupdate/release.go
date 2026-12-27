package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const repo = "slightgrey/layte-panel"

// Bounds on what is read from the network (a release is about 8 MB, 20 MB
// unpacked).
const (
	maxAPIResponse = 1 << 20
	maxChecksums   = 64 << 10
	maxArchive     = 100 << 20
	maxBinary      = 200 << 20
)

// Release is a published version.
type Release struct {
	Version     string    `json:"version"` // "0.1.49"
	URL         string    `json:"url"`     // release notes
	PublishedAt time.Time `json:"published_at"`
}

// GitHub reads releases from GitHub over HTTPS.
type GitHub struct {
	API      string // https://api.github.com
	Download string // https://github.com
	Arch     string // GOARCH
	Client   *http.Client
}

// NewGitHub returns the real release source.
func NewGitHub() GitHub {
	return GitHub{
		API: "https://api.github.com", Download: "https://github.com", Arch: runtime.GOARCH,
		Client: &http.Client{
			Timeout: 10 * time.Minute,
			// Downloads redirect to GitHub's file servers. Never leave HTTPS.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if req.URL.Scheme != "https" {
					return errors.New("refusing a redirect to a plain http address")
				}
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return nil
			},
		},
	}
}

// Latest finds the newest release (GitHub leaves out drafts and pre-releases).
func (g GitHub) Latest(ctx context.Context) (Release, error) {
	body, err := g.get(ctx, g.API+"/repos/"+repo+"/releases/latest", maxAPIResponse)
	if err != nil {
		return Release{}, fmt.Errorf("look up the latest release: %w", err)
	}
	var r struct {
		TagName     string    `json:"tag_name"`
		PublishedAt time.Time `json:"published_at"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return Release{}, fmt.Errorf("look up the latest release: %w", err)
	}
	v, ok := strings.CutPrefix(r.TagName, "v")
	if !ok || !IsRelease(v) {
		return Release{}, fmt.Errorf("the latest release has an unexpected version %q", r.TagName)
	}
	// The link is built here, not taken from the response.
	return Release{Version: v, URL: "https://github.com/" + repo + "/releases/tag/v" + v, PublishedAt: r.PublishedAt}, nil
}

// Fetch downloads a release into dir, checks its SHA-256 against the
// release's checksums.txt, and returns the path of the unpacked binary.
func (g GitHub) Fetch(ctx context.Context, version, dir string) (string, error) {
	if err := CheckVersion(version); err != nil {
		return "", err
	}
	base := g.Download + "/" + repo + "/releases/download/v" + version
	name := "layte_" + version + "_linux_" + g.Arch + ".tar.gz"
	sums, err := g.get(ctx, base+"/checksums.txt", maxChecksums)
	if err != nil {
		return "", fmt.Errorf("download checksums.txt: %w", err)
	}
	want, err := checksumOf(string(sums), name)
	if err != nil {
		return "", err
	}
	archive := filepath.Join(dir, "layte.tar.gz")
	if err := g.download(ctx, base+"/"+name, archive, want); err != nil {
		return "", fmt.Errorf("download %s: %w", name, err)
	}
	defer os.Remove(archive)
	bin := filepath.Join(dir, "layte")
	if err := unpackBinary(archive, bin); err != nil {
		return "", fmt.Errorf("unpack %s: %w", name, err)
	}
	return bin, nil
}

func (g GitHub) open(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "layte-panel")
	resp, err := g.Client.Do(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusOK:
		return resp.Body, nil
	case http.StatusForbidden, http.StatusTooManyRequests:
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub answered %d (too many requests from this server?); try again later", resp.StatusCode)
	default:
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
}

// get reads a small response into memory.
func (g GitHub) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	body, err := g.open(ctx, url)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("the response is too large")
	}
	return b, err
}

// download writes a file and checks its SHA-256 on the way.
func (g GitHub) download(ctx context.Context, url, file, want string) error {
	body, err := g.open(ctx, url)
	if err != nil {
		return err
	}
	defer body.Close()
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, maxArchive)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return errors.New("checksum mismatch; refusing to use it")
	}
	return f.Close()
}

// checksumOf finds a file's SHA-256 in checksums.txt ("<hex>  <name>" lines).
func checksumOf(sums, name string) (string, error) {
	for _, line := range strings.Split(sums, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == name {
			if b, err := hex.DecodeString(f[0]); err == nil && len(b) == sha256.Size {
				return strings.ToLower(f[0]), nil
			}
		}
	}
	return "", fmt.Errorf("checksums.txt has no entry for %s", name)
}

// unpackBinary extracts only the file "layte" from the archive.
func unpackBinary(archive, dst string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return errors.New("there is no layte binary in it")
		}
		if err != nil {
			return err
		}
		if h.Name != "layte" || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxBinary {
			return errors.New("the binary is too large")
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
}

package actions

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/slightgrey/layte-panel/internal/system"
)

// Tool provides the path of a verified program file (WP-CLI, Composer).
type Tool interface {
	Ensure(ctx context.Context) (string, error)
}

// pinned is one release of a tool and the checksum its file must have
// (hex: 64 characters = SHA-256, 128 = SHA-512).
type pinned struct {
	name, url, path, sum string
}

func (p pinned) matches(b []byte) bool {
	if len(p.sum) == sha512.Size*2 {
		return sha512Hex(b) == p.sum
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]) == p.sum
}

// download fetches and verifies a pinned tool once, then reuses it.
type download struct {
	pinned
	fs     system.FS
	client *http.Client
}

func (w download) Ensure(ctx context.Context) (string, error) {
	if b, err := w.fs.ReadFile(w.path); err == nil && w.matches(b) {
		return w.path, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "layte-panel")
	resp, err := w.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", w.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download %s: HTTP %d", w.name, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return "", fmt.Errorf("download %s: %w", w.name, err)
	}
	if !w.matches(b) {
		return "", fmt.Errorf("%s checksum mismatch; refusing to use it", w.name)
	}
	if err := w.fs.MkdirAll(path.Dir(w.path), 0o755); err != nil {
		return "", err
	}
	if err := w.fs.WriteFileAtomic(w.path, b, 0o644); err != nil {
		return "", err
	}
	return w.path, nil
}

func sha512Hex(b []byte) string {
	sum := sha512.Sum512(b)
	return hex.EncodeToString(sum[:])
}

// devTool is the dev/test stand-in: no download, a stub file.
type devTool struct {
	pinned
	fs system.FS
}

func (w devTool) Ensure(ctx context.Context) (string, error) {
	if err := w.fs.MkdirAll(path.Dir(w.path), 0o755); err != nil {
		return "", err
	}
	if ok, _ := w.fs.Exists(w.path); !ok {
		w.fs.WriteFileAtomic(w.path, []byte("<?php // dev stub for "+strings.ToLower(w.name)+"\n"), 0o644)
	}
	return w.path, nil
}

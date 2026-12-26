package api

import (
	"archive/zip"
	"compress/flate"
	"context"
	"crypto/rand"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/fileops"
	"github.com/slightgrey/layte-panel/internal/store"
)

// Several files and folders as one .zip. The page first POSTs what it picked
// and gets a ticket: the list can be long, and mistakes can still be
// answered normally. Opening the ticket's address starts a plain browser
// download. The .zip is made while it's sent, from batches the agent reads
// as the site's user, so it needs no disk space and hardly any memory.

const (
	zipTicketTTL = time.Minute
	maxZips      = 2 // at once; more of them wait
)

type zipTicket struct {
	siteID, userID int64
	params         actions.FSParams
	expires        time.Time
}

// zipTickets are picked files waiting for their download (used once).
type zipTickets struct {
	mu    sync.Mutex // guards m: requests run at the same time
	m     map[string]zipTicket
	slots chan struct{} // a full channel makes the next download wait
}

func (z *zipTickets) add(t zipTicket, now time.Time) string {
	z.mu.Lock()
	defer z.mu.Unlock()
	for id, old := range z.m {
		if now.After(old.expires) {
			delete(z.m, id)
		}
	}
	id := rand.Text()
	t.expires = now.Add(zipTicketTTL)
	z.m[id] = t
	return id
}

func (z *zipTickets) take(id string, siteID, userID int64, now time.Time) (zipTicket, bool) {
	z.mu.Lock()
	defer z.mu.Unlock()
	t, ok := z.m[id]
	if !ok || t.siteID != siteID || t.userID != userID || now.After(t.expires) {
		return zipTicket{}, false
	}
	delete(z.m, id)
	return t, true
}

// POST /api/v1/sites/{id}/files/zip {path, names} — names in the folder path;
// none means all of it. Answers with the address of the download.
func (s *server) handlePrepareZip(w http.ResponseWriter, r *http.Request) {
	site, ok := s.fsSite(w, r, false)
	if !ok {
		return
	}
	var req struct {
		Path  string   `json:"path"`
		Names []string `json:"names"`
	}
	if !decodeJSONMax(w, r, 512<<10, &req) {
		return
	}
	p := fsBase(site, r)
	p.Op, p.Path, p.Names = "pack", req.Path, req.Names
	if _, err := s.fsRead(r, p); err != nil { // a missing file is answered here
		s.writeFSError(w, "prepare zip", err)
		return
	}
	si, _ := sessionFrom(r.Context())
	id := s.zips.add(zipTicket{siteID: site.ID, userID: si.User.ID, params: p}, s.Now())
	writeJSON(w, http.StatusOK, map[string]string{"url": strings.TrimSuffix(r.URL.Path, "/") + "/" + id})
}

// GET /api/v1/sites/{id}/files/zip/{ticket}
func (s *server) handleZip(w http.ResponseWriter, r *http.Request) {
	site, ok := s.fsSite(w, r, false)
	if !ok {
		return
	}
	si, _ := sessionFrom(r.Context())
	t, ok := s.zips.take(r.PathValue("ticket"), site.ID, si.User.ID, s.Now())
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "this download has expired; start it again")
		return
	}
	select {
	case s.zips.slots <- struct{}{}:
		defer func() { <-s.zips.slots }()
	case <-r.Context().Done():
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": zipName(site, t.params)}))
	h.Set("Cache-Control", "no-store")
	err := writeZip(r.Context(), w, func(ctx context.Context, from *fileops.Cursor) (fileops.Response, error) {
		p := t.params
		p.From = from
		return s.fsRead(r, p)
	})
	if err != nil {
		if r.Context().Err() == nil {
			s.Log.Warn("zip download", "site", site.Domain, "err", err)
		}
		// Too late for an error message. Break the connection, so the browser
		// reports a failed download instead of keeping a broken .zip.
		if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
			conn.Close()
		}
	}
}

// zipName names the archive after the one picked item, or else the folder.
func zipName(site store.Site, p actions.FSParams) string {
	name := site.Domain
	if dir, err := fileops.CleanPath(p.Path); err == nil && dir != "." {
		name += "-" + path.Base(dir)
	}
	if len(p.Names) == 1 {
		name = p.Names[0]
	}
	return name + ".zip"
}

// packed are file types that are compressed already.
var packed = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true, ".mp4": true, ".webm": true, ".mov": true,
	".mp3": true, ".ogg": true, ".m4a": true, ".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".zst": true, ".7z": true,
	".rar": true, ".br": true, ".woff": true, ".woff2": true, ".pdf": true, ".docx": true, ".xlsx": true, ".pptx": true, ".phar": true,
}

// writeZip writes the batches read returns as one .zip.
func writeZip(ctx context.Context, w io.Writer, read func(context.Context, *fileops.Cursor) (fileops.Response, error)) error {
	zw := zip.NewWriter(w)
	// The fastest level: the server's CPU is the bottleneck, not the line.
	zw.RegisterCompressor(zip.Deflate, func(out io.Writer) (io.WriteCloser, error) { return flate.NewWriter(out, flate.BestSpeed) })
	var skipped []string
	var from *fileops.Cursor
	var file io.Writer // the file being written, and how much of it is there
	var name string
	var size int64
	for {
		batch, err := read(ctx, from)
		if err != nil {
			return err
		}
		skipped = append(skipped, batch.Skipped...)
		for _, part := range batch.Parts {
			if part.Offset == 0 {
				hdr := &zip.FileHeader{Name: part.Name, Modified: part.ModTime, Method: zip.Deflate}
				if part.Dir {
					hdr.Name += "/"
				}
				if part.Dir || len(part.Data) == 0 || packed[strings.ToLower(path.Ext(part.Name))] {
					hdr.Method = zip.Store
				}
				if file, err = zw.CreateHeader(hdr); err != nil {
					return err
				}
				name, size = part.Name, 0
			}
			if part.Name != name || part.Offset != size {
				return io.ErrUnexpectedEOF
			}
			if _, err := file.Write(part.Data); err != nil {
				return err
			}
			size += int64(len(part.Data))
		}
		if batch.Next == nil {
			break
		}
		from = batch.Next
	}
	if len(skipped) > 0 {
		f, err := zw.Create("NOT-INCLUDED.txt")
		if err != nil {
			return err
		}
		if _, err := io.WriteString(f, "Layte Panel left these out of the archive:\r\n\r\n"+strings.Join(skipped, "\r\n")+"\r\n"); err != nil {
			return err
		}
	}
	return zw.Close()
}

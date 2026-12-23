package main

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const maxDigits = 18 // 10**18 - 1 fits a signed 64-bit offset

// mimeTypes pins the types the contract names, plus the usual ones, so the answer does not
// depend on the host's mime tables. Anything else falls back to them, then octet-stream.
var mimeTypes = map[string]string{
	".txt": "text/plain", ".html": "text/html", ".htm": "text/html", ".shtml": "text/html",
	".xht": "application/xhtml+xml", ".xhtml": "application/xhtml+xml",
	".svg": "image/svg+xml", ".svgz": "image/svg+xml", ".xml": "text/xml",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".pdf": "application/pdf", ".json": "application/json",
	".css": "text/css", ".js": "text/javascript", ".csv": "text/csv", ".md": "text/markdown",
	".log": "text/plain", ".zip": "application/zip", ".mp4": "video/mp4",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".webm": "video/webm",
}

func guessType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if t, ok := mimeTypes[ext]; ok {
		return t
	}
	if t := mime.TypeByExtension(ext); t != "" && ext != "" {
		return t
	}
	return "application/octet-stream"
}

// fileHeaders: whoever holds the token can upload a page or an SVG and send a link to it,
// so a type the browser would run gets an opaque origin (sandbox without allow-same-origin),
// keyed on the type the browser will see, not the extension.
func fileHeaders(h http.Header, ctype string) {
	h.Set("X-Content-Type-Options", "nosniff")
	base, _, err := mime.ParseMediaType(ctype)
	if err != nil {
		base = ctype
	}
	if base == "text/html" || base == "image/svg+xml" || strings.HasSuffix(base, "xml") {
		h.Set("Content-Security-Policy", "sandbox allow-scripts")
	}
}

// guardBody closes the connection when a body arrives on a verb that never reads one.
func guardBody(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
		w.Header().Set("Connection", "close")
	}
}

// rel is the /files remainder: decoded for the filesystem, still encoded for the page.
func filesRel(r *http.Request) (decoded, encoded string) {
	return strings.TrimPrefix(r.URL.Path, "/files"), strings.TrimPrefix(r.URL.EscapedPath(), "/files")
}

func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	guardBody(w, r)
	rel, enc := filesRel(r)
	target := s.shareTarget(rel)
	switch {
	case target == "":
		s.send(w, r, 404, []byte("not found"), sendOpts{})
	case isFile(target):
		s.streamFile(w, r, target)
	case isDir(target):
		// the cookie is set here too: loading /files directly must still authenticate the
		// upload, HEAD, download and delete requests the page fires
		s.send(w, r, 200, s.sharePage(target, enc), sendOpts{setCookie: true})
	default:
		s.send(w, r, 404, []byte("not found"), sendOpts{})
	}
}

func (s *Server) streamFile(w http.ResponseWriter, r *http.Request, target string) {
	f, err := os.Open(target)
	if err != nil {
		s.send(w, r, 404, []byte("not found"), sendOpts{})
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		s.send(w, r, 404, []byte("not found"), sendOpts{})
		return
	}
	ctype := guessType(target)
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10)) // of the open file, so it is the one sent
	h.Set("Content-Disposition", "inline; filename*=UTF-8''"+pyQuote(filepath.Base(target)))
	h.Set("Cache-Control", "no-store")
	fileHeaders(h, ctype)
	w.WriteHeader(200)
	// a file that shrank leaves the promised length unmet; net/http then drops the connection
	_, _ = io.CopyN(w, f, fi.Size())
}

// header returns a non-negative header number: def when absent, ok=false when present but
// not 1 to 18 ASCII digits.
func header(r *http.Request, name string, def int64) (n int64, ok bool) {
	vals, present := r.Header[http.CanonicalHeaderKey(name)]
	if !present {
		return def, true
	}
	raw := vals[0]
	if raw == "" || len(raw) > maxDigits {
		return 0, false
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	return n, err == nil
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	rel, _ := filesRel(r)
	target, tmp := s.partPaths(rel, r.Header.Get("X-Rc-Id"))
	if target == "" {
		s.jsonError(w, r, 403, "bad target", true, nil)
		return
	}
	if folder := filepath.Dir(target); !s.withinShare(folder) || !isDir(folder) {
		s.jsonError(w, r, 404, "no such folder", true, nil)
		return
	}
	length, ok := header(r, "Content-Length", -1)
	if !ok || length < 0 {
		s.jsonError(w, r, 411, "length required", true, nil)
		return
	}
	offset, ok := header(r, "X-Rc-Offset", 0)
	if !ok {
		s.jsonError(w, r, 400, "bad offset", true, nil)
		return
	}
	total, ok := header(r, "X-Rc-Total", offset+length)
	if !ok || total <= 0 || total < offset {
		s.jsonError(w, r, 400, "bad total", true, nil)
		return
	}
	have := haveBytes(tmp)
	if offset > have { // the client is ahead of us: say what we hold
		s.jsonError(w, r, 409, "gap", true, map[string]any{"have": have})
		return
	}
	// leftover body bytes must not be read as the next request
	if remaining := s.drainBody(w, r, tmp, offset, length, target); remaining > 0 {
		w.Header().Set("Connection", "close")
	}
	now := haveBytes(tmp)
	if now < total {
		s.jsonOut(w, 200, map[string]any{"ok": true, "done": false, "have": now})
		return
	}
	if err := finalizeUpload(tmp, target); err != nil {
		logEvent("upload", filepath.Base(target), "err "+err.Error())
		s.jsonError(w, r, 500, "internal error", true, nil)
		return
	}
	rp, _ := filepath.Rel(s.cfg.Share, target)
	logEvent("upload", rp, "ok")
	s.jsonOut(w, 200, map[string]any{"ok": true, "done": true, "name": filepath.Base(target)})
}

// drainBody streams length body bytes into tmp at offset and returns how many were not
// written. A dropped or stalled link keeps the partial for the next resume; a disk error
// is logged and keeps it too. One writer per temp, no lock, as in the Python server.
func (s *Server) drainBody(w http.ResponseWriter, r *http.Request, tmp string, offset, length int64, target string) int64 {
	f, err := openTemp(tmp)
	if err != nil {
		logEvent("upload", filepath.Base(target), "err "+err.Error())
		return length
	}
	defer f.Close()
	if err := f.Truncate(offset); err != nil {
		logEvent("upload", filepath.Base(target), "err "+err.Error())
		return length
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return length
	}
	rc := http.NewResponseController(w)
	remaining := length
	buf := make([]byte, 65536)
	for remaining > 0 {
		_ = rc.SetReadDeadline(time.Now().Add(time.Minute)) // a stalled link, like the Python 60 s timeout
		n, rerr := r.Body.Read(buf[:min(int64(len(buf)), remaining)])
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				logEvent("upload", filepath.Base(target), "err "+werr.Error())
				return remaining
			}
			remaining -= int64(n)
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				return remaining
			}
			break
		}
	}
	_ = rc.SetReadDeadline(time.Time{})
	return remaining
}

func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	guardBody(w, r)
	rel, _ := filesRel(r)
	target := s.shareTarget(rel)
	if target == "" || target == s.cfg.Share || !isFile(target) {
		s.jsonError(w, r, 403, "bad target", false, nil)
		return
	}
	if err := os.Remove(target); err != nil {
		logEvent("delete", filepath.Base(target), "err "+err.Error())
		s.jsonError(w, r, 500, "internal error", false, nil)
		return
	}
	rp, _ := filepath.Rel(s.cfg.Share, target)
	logEvent("delete", rp, "ok")
	s.jsonOut(w, 200, map[string]any{"ok": true})
}

// headUpload reports how many bytes of a resumable upload are already held, as X-Rc-Have.
func (s *Server) headUpload(w http.ResponseWriter, r *http.Request) {
	guardBody(w, r)
	var have int64
	if isFiles(r.URL.Path) {
		rel, _ := filesRel(r)
		if target, tmp := s.partPaths(rel, r.Header.Get("X-Rc-Id")); target != "" {
			have = resumeOffset(tmp, target)
		}
	}
	h := w.Header()
	h.Set("X-Rc-Have", strconv.FormatInt(have, 10))
	h.Set("Content-Length", "0")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(200)
}

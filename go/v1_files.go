package main

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// The file half of api/v1.yaml: folder, download, delete. Uploads are in v1_upload.go. Every
// path here is confined to the share with the helpers of share_fs.go: a link whose target is
// outside the share does not exist, for every operation.

const (
	maxPathChars = 4096
	maxNameBytes = 255
)

// folderLimit is the most entries one listing holds.
var folderLimit = 5000

// parseFilePath reads the `path` query parameter into its names. Left out or empty it is the
// top of the share (no names) when optional. detail is "" when the path is good.
func parseFilePath(q url.Values, optional bool) (names []string, detail string) {
	vals := q["path"]
	if len(vals) > 1 {
		return nil, "path is given more than once"
	}
	v := ""
	if len(vals) == 1 {
		v = vals[0]
	}
	if v == "" {
		if optional {
			return nil, ""
		}
		return nil, "path is required"
	}
	if utf8.RuneCountInString(v) > maxPathChars {
		return nil, "path is longer than 4096 characters"
	}
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return nil, "path is not UTF-8 text without NUL"
	}
	names = strings.Split(v, "/")
	for _, n := range names {
		switch {
		case n == "" || n == "." || n == "..":
			return nil, "path has an empty name, or a name that is . or .."
		case isRcpart(n):
			return nil, "a name may not end in .rcpart"
		}
	}
	return names, ""
}

// shareLeaf resolves the folder part of names inside the share, following links, and joins
// the last name unresolved: a delete or an upload acts on a link itself. ok is false when
// that folder is not a folder inside the share.
func (s *Server) shareLeaf(names []string) (target string, ok bool) {
	parent := s.shareTarget(strings.Join(names[:len(names)-1], "/"))
	if parent == "" || !isDir(parent) {
		return "", false
	}
	return parent + "/" + names[len(names)-1], true
}

// linkInside resolves a symlink at p and says where it leads when that is inside the share
// and is not a partial upload. Anything else reads as not there.
func (s *Server) linkInside(p string) (string, bool) {
	t, ok := resolvePath(p)
	if !ok || !s.withinShare(t) || isRcpart(filepath.Base(t)) {
		return "", false
	}
	return t, true
}

func missing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG) || errors.Is(err, syscall.ELOOP)
}

func (s *Server) v1Folder(w http.ResponseWriter, r *http.Request, q url.Values) {
	guardBody(w, r)
	if !s.onlyQuery(w, r, q, "path") {
		return
	}
	names, bad := parseFilePath(q, true)
	if bad != "" {
		s.problem(w, r, 400, bad, false)
		return
	}
	dir := s.shareTarget(strings.Join(names, "/"))
	if dir == "" || !isDir(dir) {
		s.problem(w, r, 404, "no such folder", false)
		return
	}
	items, truncated, err := s.listFolder(dir)
	switch {
	case errors.Is(err, fs.ErrPermission):
		s.problem(w, r, 403, "the folder cannot be read", false)
		return
	case err != nil:
		s.problem(w, r, 404, "no such folder", false)
		return
	}
	out := map[string]any{"items": items}
	if truncated {
		out["truncated"] = true
	}
	s.v1JSON(w, 200, out)
}

type v1Entry struct {
	Name       string `json:"name"`
	IsFolder   bool   `json:"is_folder"`
	ModifiedAt string `json:"modified_at"`
	SizeBytes  *int64 `json:"size_bytes,omitempty"`
}

// listFolder reads dir in batches and stops at folderLimit entries, so a huge folder is
// never held whole. truncated means a further listable entry exists.
func (s *Server) listFolder(dir string) (items []v1Entry, truncated bool, err error) {
	items = []v1Entry{}
	d, err := os.Open(dir)
	if err != nil {
		return nil, false, err
	}
	defer d.Close()
	for {
		batch, rerr := d.ReadDir(256)
		for _, de := range batch {
			e, ok := s.entryOf(dir, de)
			if !ok {
				continue
			}
			if len(items) >= folderLimit {
				return items, true, nil
			}
			items = append(items, e)
		}
		if rerr == io.EOF {
			return items, false, nil
		}
		if rerr != nil {
			return nil, false, rerr
		}
	}
}

func (s *Server) entryOf(dir string, de fs.DirEntry) (v1Entry, bool) {
	name := de.Name()
	if !utf8.ValidString(name) || isRcpart(name) {
		return v1Entry{}, false
	}
	var fi fs.FileInfo
	var err error
	if de.Type()&fs.ModeSymlink != 0 {
		t, ok := s.linkInside(dir + "/" + name)
		if !ok {
			return v1Entry{}, false
		}
		fi, err = os.Stat(t)
	} else {
		fi, err = de.Info()
	}
	if err != nil {
		return v1Entry{}, false
	}
	e := v1Entry{Name: name, ModifiedAt: rfc3339(fi.ModTime())}
	switch {
	case fi.IsDir():
		e.IsFolder = true
	case fi.Mode().IsRegular():
		n := fi.Size()
		e.SizeBytes = &n
	default:
		return v1Entry{}, false
	}
	return e, true
}

// rfc3339 writes t as the document promises. The format has four digits for the year, and a disk
// can hold a date past that, which one client's parser would refuse with the whole folder.
func rfc3339(t time.Time) string {
	if t = t.UTC(); t.Year() < 0 || t.Year() > 9999 {
		t = time.Unix(0, 0).UTC()
	}
	return t.Format(time.RFC3339)
}

func (s *Server) v1Download(w http.ResponseWriter, r *http.Request, q url.Values) {
	guardBody(w, r)
	if !s.onlyQuery(w, r, q, "path") {
		return
	}
	names, bad := parseFilePath(q, false)
	if bad != "" {
		s.problem(w, r, 400, bad, false)
		return
	}
	target := s.shareTarget(strings.Join(names, "/"))
	if target == "" || isRcpart(filepath.Base(target)) || !isFile(target) { // a stat first: opening a pipe would block
		s.problem(w, r, 404, "no such file", false)
		return
	}
	f, err := os.Open(target)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			s.problem(w, r, 403, "the file cannot be read", false)
			return
		}
		s.problem(w, r, 404, "no such file", false)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		s.problem(w, r, 404, "no such file", false)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Length", strconv.FormatInt(fi.Size(), 10)) // of the open file, so it is the one sent
	h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+pyQuote(names[len(names)-1]))
	h.Set("Last-Modified", fi.ModTime().UTC().Format(http.TimeFormat))
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(200)
	if n, err := io.CopyN(w, f, fi.Size()); err != nil || n != fi.Size() {
		panic(http.ErrAbortHandler) // a file that shrank: the client must see a broken answer, not a short one
	}
}

func (s *Server) v1Delete(w http.ResponseWriter, r *http.Request, q url.Values) {
	guardBody(w, r)
	if !s.onlyQuery(w, r, q, "path") {
		return
	}
	names, bad := parseFilePath(q, false)
	if bad != "" {
		s.problem(w, r, 400, bad, false)
		return
	}
	target, ok := s.shareLeaf(names)
	if !ok {
		s.problem(w, r, 404, "no such file", false)
		return
	}
	fi, err := os.Lstat(target)
	switch {
	case errors.Is(err, fs.ErrPermission):
		s.problem(w, r, 403, "not permitted", false)
		return
	case err != nil:
		s.problem(w, r, 404, "no such file", false)
		return
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		t, ok := s.linkInside(target)
		if !ok {
			s.problem(w, r, 404, "no such file", false)
			return
		}
		if fi, err = os.Stat(t); err != nil {
			s.problem(w, r, 404, "no such file", false)
			return
		}
	}
	if !fi.Mode().IsRegular() {
		s.problem(w, r, 404, "no such file", false)
		return
	}
	switch err := os.Remove(target); {
	case err == nil:
		logEvent("delete", strings.Join(names, "/"), "ok")
		s.v1NoContent(w)
	case missing(err):
		s.problem(w, r, 404, "no such file", false)
	default:
		s.problem(w, r, 403, "not permitted", false)
	}
}

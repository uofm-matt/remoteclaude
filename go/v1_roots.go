package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Roots over v1. The owner names parent folders once on the computer (RC_ROOT_PARENTS), and only
// the folders right inside those can be added or removed here. A client sends back a path this
// server offered, so a path of its own making is never looked at.

type v1Root struct {
	Path      string `json:"path"`
	Removable bool   `json:"removable"`
}

type v1RootsBody struct {
	Roots   []v1Root `json:"roots"`
	Offered []string `json:"offered"`
}

// realDirs is each of paths as realDir gives it now, since a disk can come and go.
func realDirs(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		out[i] = realDir(strings.TrimSpace(p))
	}
	return out
}

// removable: path is in a folder v1 may change, and not named by the setting, for then taking it
// off the list would leave it a root.
func (s *Server) removable(path string) bool {
	return slices.Contains(realDirs(s.cfg.RootParents), filepath.Dir(path)) &&
		!slices.Contains(realDirs(splitPaths(os.Getenv("RC_PROJECT_ROOTS"))), path)
}

func (s *Server) v1RootsView() v1RootsBody {
	view := v1RootsBody{Roots: []v1Root{}, Offered: []string{}}
	current := s.extraRoots()
	for _, r := range current {
		view.Roots = append(view.Roots, v1Root{r.path, s.removable(r.path)})
	}
	named := s.configuredRootLabels()
	for _, parent := range realDirs(s.cfg.RootParents) {
		entries, _ := os.ReadDir(parent) // a parent that is away offers nothing
		for _, e := range entries {
			path := realDir(filepath.Join(parent, e.Name()))
			if filepath.Dir(path) != parent || named[strings.ToLower(filepath.Base(path))] {
				continue // a link that leads elsewhere, or the name of a root, which may be away
			}
			if status, _ := s.rootProblem(path, current); status == "" && !slices.Contains(view.Offered, path) {
				view.Offered = append(view.Offered, path)
			}
		}
	}
	slices.Sort(view.Offered)
	view.Offered = view.Offered[:min(len(view.Offered), v1MaxProjects)]
	return view
}

func (s *Server) v1Roots(w http.ResponseWriter, r *http.Request, q url.Values) {
	if s.onlyQuery(w, r, q) {
		s.v1JSON(w, 200, s.v1RootsView())
	}
}

func (s *Server) v1AddRoot(w http.ResponseWriter, r *http.Request, q url.Values) {
	var b struct {
		Path json.RawMessage `json:"path"`
	}
	if !s.decodeBody(w, r, &b) || !s.noQuery(w, r, q) {
		return
	}
	path, ok := jsonString(b.Path, 4096)
	if !ok || path == "" {
		s.problem(w, r, 400, "path must be a string of 1 to 4096 characters", false)
		return
	}
	view := s.v1RootsView()
	if slices.ContainsFunc(view.Roots, func(r v1Root) bool { return r.Path == path }) {
		s.v1NoContent(w)
		return
	}
	if !slices.Contains(view.Offered, path) {
		s.problem(w, r, 409, "that is not one of the folders this computer offers", false)
		return
	}
	status, reason := s.addRootPath(path)
	logEvent("addroot", path, status)
	switch status {
	case "added", "exists":
		s.v1NoContent(w)
	case "failed":
		s.problem(w, r, 507, "the list of roots could not be stored: "+reason, false)
	default:
		s.problem(w, r, 409, reason, false)
	}
}

func (s *Server) v1RemoveRoot(w http.ResponseWriter, r *http.Request, q url.Values) {
	if !s.onlyQuery(w, r, q, "path") {
		return
	}
	path := q.Get("path")
	if len(q["path"]) != 1 || path == "" || utf8.RuneCountInString(path) > 4096 {
		s.problem(w, r, 400, "path has to be given once, in 1 to 4096 characters", false)
		return
	}
	// not only the roots shown: one that is away would be back with its folder
	if !slices.Contains(realDirs(s.rootLines()), path) {
		s.v1NoContent(w)
		return
	}
	if !s.removable(path) {
		s.problem(w, r, 409, "that root is set on the computer and is removed there", false)
		return
	}
	err := s.dropRoot(path)
	if err != nil {
		logEvent("droproot", path, "failed")
		s.problem(w, r, 507, "the list of roots could not be stored: "+err.Error(), false)
		return
	}
	logEvent("droproot", path, "removed")
	s.v1NoContent(w)
}

// dropRoot takes path off the list. The folder and what is in it stay as they are.
func (s *Server) dropRoot(path string) error {
	rootsMu.Lock()
	defer rootsMu.Unlock()
	listed, err := s.rootsFile()
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(listed), func(raw json.RawMessage) bool {
		var p string
		return json.Unmarshal(raw, &p) == nil && realDir(strings.TrimSpace(p)) == path
	})
	if len(kept) == len(listed) {
		return nil
	}
	return s.storeRoots(kept)
}

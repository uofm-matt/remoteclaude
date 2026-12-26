package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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

func (s *Server) v1RootsView() v1RootsBody {
	view := v1RootsBody{Roots: []v1Root{}, Offered: []string{}}
	current := s.extraRoots()
	var fixed []string // named by the setting, so taking it out of the file would not remove it
	for _, p := range splitPaths(os.Getenv("RC_PROJECT_ROOTS")) {
		fixed = append(fixed, realDir(p))
	}
	for _, r := range current {
		view.Roots = append(view.Roots, v1Root{r.path,
			slices.Contains(s.cfg.RootParents, filepath.Dir(r.path)) && !slices.Contains(fixed, r.path)})
	}
	for _, parent := range s.cfg.RootParents {
		entries, _ := os.ReadDir(parent) // a parent that is away offers nothing
		for _, e := range entries {
			path := realDir(filepath.Join(parent, e.Name()))
			if filepath.Dir(path) != parent || rootsMap(current)[filepath.Base(path)] == path {
				continue // a link that leads elsewhere, or a root already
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

func (v v1RootsBody) at(path string) int {
	return slices.IndexFunc(v.Roots, func(r v1Root) bool { return r.Path == path })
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
	if view.at(path) >= 0 {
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
	if len(q["path"]) != 1 || path == "" {
		s.problem(w, r, 400, "path has to be given once", false)
		return
	}
	view := s.v1RootsView()
	at := view.at(path)
	if at < 0 {
		s.v1NoContent(w)
		return
	}
	if !view.Roots[at].Removable {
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
	return s.storeRoots(slices.DeleteFunc(listed, func(raw json.RawMessage) bool {
		var p string
		return json.Unmarshal(raw, &p) == nil && realDir(p) == path
	}))
}

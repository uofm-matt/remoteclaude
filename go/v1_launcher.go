package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The launcher half of v1: launch, stop, create, settings. Status is in v1_status.go. These
// call the same launch, stop, createProject and toggle code the old routes do, and add what
// v1 promises on top: a typed body, a status with one meaning, and launches and stops of one
// project taking turns.

// projLocks hands out one mutex per project, per server. v1 launch and stop hold it for the
// whole call, so a second call waits for the first and then reports what it finds.
type projLocks struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

var v1Locks sync.Map // *Server -> *projLocks

func (s *Server) lockProject(proj string) (unlock func()) {
	v, _ := v1Locks.LoadOrStore(s, &projLocks{m: map[string]*sync.Mutex{}})
	pl := v.(*projLocks)
	pl.mu.Lock()
	m := pl.m[proj]
	if m == nil {
		m = &sync.Mutex{}
		pl.m[proj] = m
	}
	pl.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// jsonString reads a member that must be a string of at most max characters. ok is false for
// a missing member, null, another type, or a string that is too long.
func jsonString(raw json.RawMessage, max int) (string, bool) {
	var v string
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &v) != nil {
		return "", false
	}
	return v, utf8.RuneCountInString(v) <= max
}

// jsonBool reads an optional boolean. present is false when the member is missing; ok is
// false when it is there and is not true or false (null included).
func jsonBool(raw json.RawMessage) (val, present, ok bool) {
	if len(raw) == 0 {
		return false, false, true
	}
	if json.Unmarshal(raw, &val) != nil || bytes.Equal(raw, []byte("null")) {
		return false, true, false
	}
	return val, true, true
}

// noQuery refuses any query parameter. It runs after the body is read, so the refusal keeps
// the connection.
func (s *Server) noQuery(w http.ResponseWriter, r *http.Request, q url.Values) bool {
	if len(q) == 0 {
		return true
	}
	s.problem(w, r, 400, "this operation takes no query parameters", false)
	return false
}

func (s *Server) v1Result(w http.ResponseWriter, proj string, changed bool) {
	s.v1JSON(w, 200, map[string]any{"changed": changed, "project": s.v1ProjectView(proj)})
}

type launchBody struct {
	Project json.RawMessage `json:"project"`
	Model   json.RawMessage `json:"model"`
}

// launchFailure is the reason shown to a person. The old reason for an expired login names
// the Mac and holds a dash, so v1 says it in neutral ASCII.
func launchFailure(reason string) string {
	switch {
	case strings.HasPrefix(reason, "login expired"):
		_, said, _ := strings.Cut(reason, saidMark)
		return "Claude looks logged out. Run claude /login on the computer. It said: " + said
	case reason == "":
		return "the session did not start"
	}
	return reason
}

func (s *Server) v1Launch(w http.ResponseWriter, r *http.Request, q url.Values) {
	var b launchBody
	if !s.decodeBody(w, r, &b) || !s.noQuery(w, r, q) {
		return
	}
	proj, ok := jsonString(b.Project, 511)
	if !ok {
		s.problem(w, r, 400, "project must be a string of at most 511 characters", false)
		return
	}
	models, model := s.v1Models()
	if len(b.Model) > 0 && !bytes.Equal(b.Model, []byte("null")) {
		asked, ok := jsonString(b.Model, 100)
		if !ok || !modelListed(models, asked) {
			s.problem(w, r, 400, "model is not one of the models in the status", false)
			return
		}
		model = asked
	}
	if !contains(s.projects(), proj) {
		s.problem(w, r, 404, "no such project", false)
		return
	}
	unlock := s.lockProject(proj)
	defer unlock()
	status, reason := s.launch(proj, model)
	logEvent("launch", proj, status)
	if status == "failed" {
		s.problem(w, r, 409, launchFailure(reason), false)
		return
	}
	s.v1Result(w, proj, status == "launched")
}

func modelListed(models []v1Model, id string) bool {
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	return false
}

type stopBody struct {
	Project json.RawMessage `json:"project"`
	Kind    json.RawMessage `json:"kind"`
}

func (s *Server) v1Stop(w http.ResponseWriter, r *http.Request, q url.Values) {
	var b stopBody
	if !s.decodeBody(w, r, &b) || !s.noQuery(w, r, q) {
		return
	}
	proj, ok := jsonString(b.Project, 511)
	kind, _ := jsonString(b.Kind, 16)
	if !ok || !slices.Contains([]string{"launcher", "desk", "external"}, kind) {
		s.problem(w, r, 400, "project is a string and kind is launcher, desk or external", false)
		return
	}
	// a session outlives its project's folder, and must still be closable
	if !contains(s.projects(), proj) && (kind != "launcher" || !s.runningSessions()[proj]) {
		s.problem(w, r, 404, "no such project", false)
		return
	}
	unlock := s.lockProject(proj)
	defer unlock()
	if kind == "external" {
		if own := s.launcherIn(proj); own != "" && own != proj {
			s.problem(w, r, 409, "the launcher started that session, for "+own+", which is the same folder", false)
			return
		}
	}
	changed, left := s.v1StopKind(proj, kind)
	if left {
		logEvent("stop", proj, kind+" failed")
		s.problem(w, r, 409, "it is still running after an interrupt and a kill", false)
		return
	}
	logEvent("stop", proj, kind)
	s.v1Result(w, proj, changed)
}

// launcherIn is the project whose launcher session is live in proj's folder, or empty. It can be
// another one, when a link makes one folder two projects.
func (s *Server) launcherIn(proj string) string {
	dir := realDir(s.projectDir(proj))
	for p := range s.runningSessions() {
		if realDir(s.projectDir(p)) == dir {
			return p
		}
	}
	return ""
}

// v1StopKind closes the one kind of session. changed is true if something was closed; left
// is true when a session of that kind is still live afterwards. Closing a launcher session
// never falls through to an external one, which the old stop does.
func (s *Server) v1StopKind(proj, kind string) (changed, left bool) {
	if kind == "launcher" {
		sess := sessionName(proj)
		if !s.hasSession(sess) {
			return false, false
		}
		stopped := s.gracefulStop(sess, time.Duration(s.cfg.StopWait*float64(time.Second)))
		if stopped {
			s.forgetStates(proj)
		}
		s.st().desk.invalidate()
		return stopped, !stopped
	}
	remote := kind == "external"
	var status string
	if !remote {
		status, _ = s.deskStop(proj)
	} else if s.hasSession(sessionName(proj)) {
		return false, false // what the scan would find is the launcher's own, and it stays
	} else {
		status, _ = s.pidStop(proj, kindRemote, "stopext")
	}
	// A process that survives its kill, or one whose kind ps would not say, still shows.
	for range 10 {
		s.st().desk.invalidate()
		if !contains(s.badged(remote), proj) {
			return status == "stopped", false
		}
		time.Sleep(200 * time.Millisecond)
	}
	return status == "stopped", true
}

type newProjectBody struct {
	Name json.RawMessage `json:"name"`
}

func (s *Server) v1CreateProject(w http.ResponseWriter, r *http.Request, q url.Values) {
	var b newProjectBody
	if !s.decodeBody(w, r, &b) || !s.noQuery(w, r, q) {
		return
	}
	name, ok := jsonString(b.Name, 255)
	if !ok || !nameRE.MatchString(name) {
		s.problem(w, r, 400, "name starts with a letter or digit, then letters, digits, dash or underscore, at most 255", false)
		return
	}
	if s.cfg.Groups[name] || s.configuredRootLabels()[strings.ToLower(name)] {
		s.problem(w, r, 409, name+" is a category or a root, not a project", false)
		return
	}
	status, reason := s.createProject(name)
	logEvent("create", name, status)
	switch status {
	case "created":
		s.v1Result(w, name, true)
	case "exists":
		if !s.isExactDir(name) {
			s.problem(w, r, 409, name+" is taken by a file or by another spelling of the name", false)
			return
		}
		s.v1Result(w, name, false)
	case "badname":
		s.problem(w, r, 409, reason, false)
	default:
		s.problem(w, r, 507, "the project could not be stored: "+reason, false)
	}
}

// isExactDir is true when the project folder is there under exactly this spelling. A lookup
// by name would also match another spelling on a disk that ignores case, so the folder's
// entries are compared.
func (s *Server) isExactDir(name string) bool {
	entries, err := os.ReadDir(s.cfg.Parent)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Name() == name {
			return dirExists(filepath.Join(s.cfg.Parent, name))
		}
	}
	return false
}

type settingsBody struct {
	Fork     json.RawMessage `json:"fork"`
	Worktree json.RawMessage `json:"worktree"`
}

func (s *Server) v1PutSettings(w http.ResponseWriter, r *http.Request, q url.Values) {
	var b settingsBody
	if !s.decodeBody(w, r, &b) || !s.noQuery(w, r, q) {
		return
	}
	fork, hasFork, okFork := jsonBool(b.Fork)
	worktree, hasWorktree, okWorktree := jsonBool(b.Worktree)
	if !okFork || !okWorktree || (!hasFork && !hasWorktree) {
		s.problem(w, r, 400, "send fork, worktree or both, each true or false", false)
		return
	}
	set := map[string]bool{}
	if hasFork {
		set["fork"] = fork
	}
	if hasWorktree {
		set["worktree"] = worktree
	}
	if err := s.storeToggles(set); err != nil {
		logEvent("settings", "-", "failed")
		s.problem(w, r, 507, "the settings could not be stored", false)
		return
	}
	logEvent("settings", "-", "set")
	s.v1NoContent(w)
}

// storeToggles writes every switch in set in one atomic replace, so a client that sends both
// never leaves one of them changed after a failure.
func (s *Server) storeToggles(set map[string]bool) error {
	settingsMu.Lock()
	defer settingsMu.Unlock()
	t := s.toggles()
	for k, v := range set {
		t[k] = v
	}
	b, _ := json.Marshal(t)
	return writeAtomic(s.cfg.SettingsFile, "settings.", b)
}

package main

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The view half of the v1 launcher: what getStatus and every ProjectResult say about
// projects and their sessions. Each slow part (tmux, the process scan, git, the login probe)
// is read in its own goroutine against one deadline, and a part that misses it is left out of
// the answer (or `unknown`, for the login) while its goroutine goes on to fill the cache.

// v1StatusBudget is how long one answer waits for its slowest part. The contract says 5 s.
var v1StatusBudget = 4 * time.Second

const (
	v1MaxProjects  = 5000
	v1FallbackPin  = "claude-sonnet-5-6"
	v1GitDirectory = ".git"
)

type v1Model struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// v1ModelTable is every full ID in modelAliases, in display order: newest of each family
// first, then the older ones. A test keeps it equal to the allowlist.
var v1ModelTable = []v1Model{
	{"claude-sonnet-5-6", "Sonnet 5.6"},
	{"claude-opus-5-6", "Opus 5.6"},
	{"claude-haiku-5-5", "Haiku 5.5"},
	{"claude-fable-5-2", "Fable 5.2"},
	{"claude-sonnet-5-5", "Sonnet 5.5"},
	{"claude-sonnet-5", "Sonnet 5"},
	{"claude-opus-5-5", "Opus 5.5"},
	{"claude-opus-5", "Opus 5"},
	{"claude-haiku-4-5-20251001", "Haiku 4.5"},
	{"claude-fable-5-1", "Fable 5.1"},
}

// v1Models is the picker list and the default a launch uses when it names none. A configured
// pin that is not in the table is added, labelled by its id, so the default is always listed.
func (s *Server) v1Models() ([]v1Model, string) {
	def := s.model()
	if def == "" {
		def = v1FallbackPin
	}
	models := append([]v1Model(nil), v1ModelTable...)
	for _, m := range models {
		if m.ID == def {
			return models, def
		}
	}
	return append(models, v1Model{def, def}), def
}

type v1Git struct {
	Branch string `json:"branch"`
	Dirty  bool   `json:"dirty"`
}

type v1Session struct {
	Kind  string `json:"kind"`
	State string `json:"state"`
	Model string `json:"model,omitempty"`
}

type v1Project struct {
	ID       string      `json:"id"`
	Sessions []v1Session `json:"sessions"`
	Git      *v1Git      `json:"git,omitempty"`
}

// v1Facts is what one answer learned about the machine. A have* flag false means that part
// missed the deadline and says nothing.
type v1Facts struct {
	launchers    map[string]string // project -> model id read off the session's command line
	haveLaunch   bool
	states       map[string]string
	desk, ext    map[string]bool
	haveDesk     bool
	git          map[string]*gitInfo
	login        string
	models       map[string]bool
	startingProj map[string]bool
}

// v1Launchers is {project: model} for every live rc-* tmux session. The model is the value
// after --model in the command the session was started with (tmux keeps it as
// pane_start_command), so it is right for a session started before this server did, and ""
// when the command names none.
func (s *Server) v1Launchers() map[string]string {
	out := map[string]string{}
	res := s.tmux("list-panes", "-a", "-F", "#{session_name}:#{pane_start_command}")
	for _, line := range strings.Split(res.out, "\n") {
		name, cmd, _ := strings.Cut(line, ":") // which tmux takes out of a session's name
		proj, ok := sessionProject(name)
		if !ok {
			continue
		}
		if _, seen := out[proj]; !seen {
			out[proj] = ""
		}
		f := strings.Fields(cmd)
		for i := 0; i+1 < len(f); i++ {
			if f[i] == "--model" && out[proj] == "" {
				out[proj] = strings.Trim(f[i+1], `'"`)
			}
		}
	}
	return out
}

func within[T any](deadline time.Time, fn func() T) (T, bool) {
	ch := make(chan T, 1)
	go func() { ch <- fn() }()
	select {
	case v := <-ch:
		return v, true
	case <-time.After(time.Until(deadline)):
		var zero T
		return zero, false
	}
}

// v1Gather reads the machine for ids, all parts together, until deadline.
func (s *Server) v1Gather(ids []string, withLogin bool, deadline time.Time) *v1Facts {
	f := &v1Facts{login: "unknown", models: map[string]bool{}, startingProj: map[string]bool{}}
	models, _ := s.v1Models()
	for _, m := range models {
		f.models[m.ID] = true
	}
	st := s.st()
	st.mu.Lock()
	for p := range st.launching {
		f.startingProj[p] = true
	}
	st.mu.Unlock()

	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	run(func() {
		got, ok := within(deadline, s.v1Launchers)
		f.launchers, f.haveLaunch = v1Last.launchers.keep(got, ok)
	})
	run(func() { f.states, _ = within(deadline, s.sessionStates) })
	run(func() {
		got, ok := within(deadline, func() v1Scan { return v1Scan{s.badged(false), s.badged(true)} })
		got, _ = v1Last.scan.keep(got, ok)
		f.haveDesk = ok
		f.desk, f.ext = toSet(got.desk), toSet(got.ext)
	})
	run(func() {
		f.git, _ = within(deadline, func() map[string]*gitInfo { return s.v1GitStates(ids) })
	})
	if withLogin {
		run(func() {
			if got, ok := within(deadline, func() string { return st.login.get(struct{}{}) }); ok {
				f.login = v1Login(got)
			}
		})
	}
	wg.Wait()
	return f
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func v1Login(probe string) string {
	switch probe {
	case "ok":
		return "ok"
	case "loggedout":
		return "logged_out"
	}
	return "unknown"
}

// v1GitStates is git state for the projects whose own folder holds a .git: the contract leaves
// the state out for a folder that is only inside someone else's work tree.
func (s *Server) v1GitStates(ids []string) map[string]*gitInfo {
	roots := s.extraRoots()
	var repos []string
	for _, id := range ids {
		if _, err := os.Lstat(filepath.Join(s.projectDirIn(roots, id), v1GitDirectory)); err == nil {
			repos = append(repos, id)
		}
	}
	return s.gitStates(repos)
}

func (f *v1Facts) project(id string) v1Project {
	p := v1Project{ID: id, Sessions: []v1Session{}}
	model, running := f.launchers[id]
	launcherLive := running || f.startingProj[id]
	if launcherLive {
		sess := v1Session{Kind: "launcher", State: "unknown"}
		if f.startingProj[id] {
			sess.State = "starting"
		} else if st, ok := f.states[id]; ok {
			sess.State = st
		}
		if f.models[model] {
			sess.Model = model
		}
		p.Sessions = append(p.Sessions, sess)
	}
	if f.desk[id] {
		p.Sessions = append(p.Sessions, v1Session{Kind: "desk", State: "unknown"})
	}
	if f.ext[id] && !launcherLive {
		p.Sessions = append(p.Sessions, v1Session{Kind: "external", State: "unknown"})
	}
	if g := f.git[id]; g != nil && g.B != "" {
		p.Git = &v1Git{Branch: g.B, Dirty: g.D}
	}
	return p
}

type v1StatusBody struct {
	API          int         `json:"api"`
	Truncated    bool        `json:"truncated,omitempty"`
	Host         string      `json:"host"`
	Build        string      `json:"build"`
	Login        string      `json:"login"`
	Settings     v1Settings  `json:"settings"`
	Models       []v1Model   `json:"models"`
	DefaultModel string      `json:"default_model"`
	Projects     []v1Project `json:"projects"`
	// of the token that asks, in UTC
	TokenExpiresAt string `json:"token_expires_at"`
}

type v1Settings struct {
	Fork     bool `json:"fork"`
	Worktree bool `json:"worktree"`
}

// v1StoredSettings are the switches as stored, not as they act now.
func (s *Server) v1StoredSettings() v1Settings {
	return v1Settings{Fork: s.resume() == "fork", Worktree: s.spawn() == "worktree"}
}

// v1ProjectView is one project's current view, from a fresh process scan.
func (s *Server) v1ProjectView(id string) v1Project {
	s.st().desk.invalidate()
	return s.v1Gather([]string{id}, false, time.Now().Add(v1StatusBudget)).project(id)
}

func (s *Server) v1Status(w http.ResponseWriter, r *http.Request, q url.Values) {
	if !s.onlyQuery(w, r, q) {
		return
	}
	deadline := time.Now().Add(v1StatusBudget)
	ids, ok := within(deadline, s.projects)
	ids, _ = v1Last.ids.keep(ids, ok)
	sort.Strings(ids)
	body := v1StatusBody{API: 1, Host: hostName(), Build: s.version(), Settings: s.v1StoredSettings(),
		TokenExpiresAt: s.tokenEnd(bearer(r)).UTC().Format(time.RFC3339)}
	if body.Build == "" {
		body.Build = "unknown"
	}
	body.Models, body.DefaultModel = s.v1Models()
	if len(ids) > v1MaxProjects {
		ids, body.Truncated = ids[:v1MaxProjects], true
	}
	f := s.v1Gather(ids, true, deadline)
	body.Login = f.login
	for proj := range f.launchers { // one whose folder is gone still has a session to stop
		if !body.Truncated && !contains(ids, proj) {
			ids = append(ids, proj)
		}
	}
	sort.Strings(ids)
	body.Projects = make([]v1Project, len(ids))
	for i, id := range ids {
		body.Projects[i] = f.project(id)
	}
	s.v1JSON(w, 200, body)
}

// v1Scan is what one pass over the processes finds.
type v1Scan struct{ desk, ext []string }

// lastGood holds the newest answer of a part that finished in time. A part that misses the
// deadline then shows what it said last, not "nothing", so a slow scan does not make every
// session look gone for one poll.
type lastGood[T any] struct {
	mu  sync.Mutex
	val T
}

func (l *lastGood[T]) keep(got T, ok bool) (T, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ok {
		l.val = got
		return got, true
	}
	return l.val, false
}

var v1Last struct {
	launchers lastGood[map[string]string]
	scan      lastGood[v1Scan]
	ids       lastGood[[]string]
}

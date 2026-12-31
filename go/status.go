package main

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// ttlCache caches fn per key for ttl(), with single-flight (concurrent misses on one key
// wait for the first computation instead of each forking the work) and an invalidate that
// also drops any fill that was in flight when it ran.
type ttlCache[K comparable, V any] struct {
	mu    sync.Mutex
	ttl   func() time.Duration
	fn    func(K) V
	vals  map[K]ttlEntry[V]
	gates map[K]*sync.Mutex
	gen   int
}

type ttlEntry[V any] struct {
	until time.Time
	v     V
}

func newTTLCache[K comparable, V any](ttl func() time.Duration, fn func(K) V) *ttlCache[K, V] {
	return &ttlCache[K, V]{ttl: ttl, fn: fn, vals: map[K]ttlEntry[V]{}, gates: map[K]*sync.Mutex{}}
}

func (c *ttlCache[K, V]) fresh(k K) (V, bool) {
	e, ok := c.vals[k]
	return e.v, ok && time.Now().Before(e.until)
}

func (c *ttlCache[K, V]) get(k K) V {
	c.mu.Lock()
	if v, ok := c.fresh(k); ok {
		c.mu.Unlock()
		return v
	}
	gen := c.gen
	gate := c.gates[k]
	if gate == nil {
		gate = &sync.Mutex{}
		c.gates[k] = gate
	}
	c.mu.Unlock()

	gate.Lock()
	defer gate.Unlock()
	c.mu.Lock()
	if v, ok := c.fresh(k); ok {
		c.mu.Unlock()
		return v
	}
	c.mu.Unlock()

	v := c.fn(k)
	c.mu.Lock()
	// an invalidate during the computation bumped the generation: this result is stale
	if gen == c.gen {
		c.vals[k] = ttlEntry[V]{time.Now().Add(c.ttl()), v}
	}
	delete(c.gates, k)
	c.mu.Unlock()
	return v
}

func (c *ttlCache[K, V]) invalidate() {
	c.mu.Lock()
	clear(c.vals)
	c.gen++
	c.mu.Unlock()
}

// state is what a Server keeps between requests. It lives here, keyed by server, so the
// Server struct in main.go needs no field for it.
type state struct {
	login *ttlCache[struct{}, string]
	git   *ttlCache[string, *gitInfo]
	desk  *ttlCache[struct{}, []claudeProc]

	mu        sync.Mutex
	launching map[string]bool
	trustMu   sync.Mutex

	upload *uploadState
	locks  sync.Map // project -> *sync.Mutex, see lockProject
}

var states sync.Map // *Server -> *state

func seconds(v float64) func() time.Duration {
	return func() time.Duration { return time.Duration(v * float64(time.Second)) }
}

func (s *Server) st() *state {
	if v, ok := states.Load(s); ok {
		return v.(*state)
	}
	st := &state{launching: map[string]bool{}, upload: &uploadState{
		paths: map[string]*pathLock{}, stored: map[string]*list.Element{}, order: list.New(),
	}}
	st.login = newTTLCache(seconds(60), func(struct{}) string { return s.probeLogin() })
	st.git = newTTLCache(seconds(s.cfg.GitTTL), s.gitState)
	st.desk = newTTLCache(seconds(s.cfg.DeskTTL), func(struct{}) []claudeProc { return scanClaudes() })
	v, _ := states.LoadOrStore(s, st)
	return v.(*state)
}

// probeLogin is "ok", "loggedout" or "unknown" from `claude auth status`. It spawns a
// process and the phone polls, so it is cached for a minute by the caller.
func (s *Server) probeLogin() string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.cfg.ClaudeBin, "auth", "status")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) { // not run at all; a nonzero exit still prints
		return "unknown"
	}
	var d any
	if json.Unmarshal(out, &d) != nil {
		return "unknown"
	}
	m, ok := d.(map[string]any)
	if !ok {
		return "unknown"
	}
	if truthy(m["loggedIn"]) {
		return "ok"
	}
	return "loggedout"
}

// truthy is Python truthiness for a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

var rank = map[string]int{"working": 3, "waiting": 2, "idle": 1}

// sessionStates is {project: most urgent turn state} from the files the state hook writes. A
// file that is stale, torn, wrongly shaped or unreadable is skipped, never raised.
func (s *Server) sessionStates() map[string]string {
	out := map[string]string{}
	ttl := envFloat("RC_STATE_TTL", 3600)
	now := float64(time.Now().UnixNano()) / 1e9
	entries, err := os.ReadDir(s.cfg.StateDir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.cfg.StateDir, e.Name()))
		if err != nil || !utf8.Valid(b) {
			continue
		}
		var d map[string]any
		if json.Unmarshal(b, &d) != nil {
			continue
		}
		state, _ := d["state"].(string)
		ts, isNum := d["ts"].(float64)
		if _, known := rank[state]; !known || !isNum || math.IsInf(ts, 0) || math.IsNaN(ts) || now-ts > ttl {
			continue
		}
		proj, _ := d["project"].(string)
		if proj != "" && rank[state] > rank[out[proj]] {
			out[proj] = state
		}
	}
	return out
}

// forgetStates drops what proj's ended sessions left. One that crashed or was killed never ran
// its SessionEnd hook, and its last state would go on speaking for the project until
// RC_STATE_TTL, over the next session's own.
func (s *Server) forgetStates(proj string) {
	entries, _ := os.ReadDir(s.cfg.StateDir)
	for _, e := range entries {
		f := filepath.Join(s.cfg.StateDir, e.Name())
		if filepath.Ext(f) != ".json" {
			continue
		}
		var d struct{ Project any }
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &d) == nil && d.Project == proj {
			_ = os.Remove(f)
		}
	}
}

type statusSettings struct {
	Fork     bool `json:"fork"`
	Worktree bool `json:"worktree"`
}

type statusView struct {
	Projects []string            `json:"projects"`
	Running  []string            `json:"running"`
	Login    string              `json:"login"`
	States   map[string]string   `json:"states"`
	Desk     []string            `json:"desk"`
	Extrc    []string            `json:"extrc"`
	Git      map[string]*gitInfo `json:"git"`
	Roots    map[string]string   `json:"roots"`
	Model    string              `json:"model"`
	Settings statusSettings      `json:"settings"`
}

// statusPayload is the live view the phone polls. The login probe, the desk scan and git run
// together, so a cold load waits for the slowest; the TTL caches bound how often each forks.
func (s *Server) statusPayload() statusView {
	projs := s.projects()
	running := s.runningSessions()
	var login string
	var desk []string
	var git map[string]*gitInfo
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); login = s.st().login.get(struct{}{}) }()
	go func() { defer wg.Done(); desk = s.badged(false) }()
	go func() { defer wg.Done(); git = s.gitStates(projs) }()
	wg.Wait()

	run := make([]string, 0, len(running))
	for p := range running {
		run = append(run, p)
	}
	sort.Strings(run)
	ext := []string{}
	for _, p := range s.badged(true) {
		if !running[p] { // external RC, minus any shown as a launcher tmux session
			ext = append(ext, p)
		}
	}
	// fork only takes effect on a same-dir resume, so it reads off while worktree is on
	return statusView{
		Projects: projs,
		Running:  run,
		Login:    login,
		States:   s.sessionStates(),
		Desk:     desk,
		Extrc:    ext,
		Git:      git,
		Roots:    rootsMap(s.extraRoots()),
		Model:    s.model(),
		Settings: statusSettings{
			Fork:     s.resume() == "fork" && s.spawn() == "same-dir",
			Worktree: s.spawn() == "worktree",
		},
	}
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	s.jsonOut(w, 200, s.statusPayload())
}

var buildStamp struct {
	once sync.Once
	v    string
}

// version is a 12-hex hash of this executable, so it changes iff the code does. Blank when
// the executable cannot be read: a partial hash would pass for a real build.
func (s *Server) version() string {
	buildStamp.once.Do(func() {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		buildStamp.v = hex.EncodeToString(h.Sum(nil))[:12]
	})
	return buildStamp.v
}

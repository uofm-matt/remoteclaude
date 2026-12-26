package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A sealed world: its own home, projects, state dir, settings, tokens, tmux socket and a
// stand-in claude. Nothing here can see a real session or the real token.

const v1TestToken = "rcd_testtoken"

const fakeClaude = `#!/bin/sh
case "$1 $2" in "auth status") [ -e '%ROOT%/slow-auth' ] && sleep 3; cat '%ROOT%/auth.json'; exit 0;; esac
[ -e .claude-dies ] && { cat .claude-dies; exit 1; }
n=0
trap 'n=$((n+1)); [ $n -ge 2 ] && exit 0' INT
while :; do sleep 0.1; done
`

type v1World struct {
	t      *testing.T
	root   string
	s      *Server
	url    string
	client *http.Client
}

func newV1World(t *testing.T) *v1World {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	root, err := os.MkdirTemp("/tmp", "rcg-")
	if err != nil {
		t.Fatal(err)
	}
	root, _ = filepath.EvalSymlinks(root)
	w := &v1World{t: t, root: root}
	for _, d := range []string{"projects", "share", "states", "config", "home"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.write("auth.json", `{"loggedIn": true}`, 0o644)
	w.write("claude", strings.ReplaceAll(fakeClaude, "%ROOT%", root), 0o755)
	realTmux, _ := exec.LookPath("tmux")
	sock := filepath.Join(root, "tmux.sock")
	w.write("tmux", "#!/bin/sh\nexec '"+realTmux+"' -S '"+sock+"' \"$@\"\n", 0o755)
	tmuxPath.once.Do(func() {})
	tmuxPath.bin = filepath.Join(root, "tmux")
	sum := sha256.Sum256([]byte(v1TestToken))
	if err := saveDevices(filepath.Join(root, "config", "devices.json"),
		deviceFile{Devices: []device{{ID: "t", Name: "t", SHA256: hex.EncodeToString(sum[:]), Created: time.Now().UTC().Format(time.RFC3339)}}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RC_MODEL", "")
	os.Unsetenv("RC_MODEL")
	w.s = &Server{cfg: &Config{
		Parent: filepath.Join(root, "projects"), Share: filepath.Join(root, "share"),
		StateDir:  filepath.Join(root, "states"),
		TokenFile: filepath.Join(root, "config", "token"), RootsFile: filepath.Join(root, "config", "roots.json"),
		SettingsFile: filepath.Join(root, "config", "settings.json"), Token: "legacy",
		StopWait: 5, GitTTL: 0.01, DeskTTL: 0.01, GitBin: "git", TmuxBin: "tmux",
		ClaudeBin: filepath.Join(root, "claude"), Groups: map[string]bool{"grp": true},
		Home: filepath.Join(root, "home"),
	}}
	ts := httptest.NewTLSServer(w.s)
	w.url, w.client = ts.URL+v1Prefix, ts.Client()
	t.Cleanup(func() {
		ts.Close()
		_ = exec.Command(filepath.Join(root, "tmux"), "kill-server").Run()
		os.RemoveAll(root)
	})
	return w
}

func (w *v1World) write(rel, content string, mode os.FileMode) {
	w.t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(w.root, rel)), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.root, rel), []byte(content), mode); err != nil {
		w.t.Fatal(err)
	}
}

func (w *v1World) mkproject(name string, git bool) {
	w.t.Helper()
	dir := filepath.Join(w.root, "projects", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		w.t.Fatal(err)
	}
	if git {
		if err := exec.Command("git", "-C", dir, "init", "-q").Run(); err != nil {
			w.t.Fatal(err)
		}
	}
}

type v1Reply struct {
	code  int
	ctype string
	body  string
	m     map[string]any
}

func (w *v1World) do(method, path, body string) v1Reply {
	w.t.Helper()
	req, _ := http.NewRequest(method, w.url+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+v1TestToken)
	res, err := w.client.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	rep := v1Reply{code: res.StatusCode, ctype: res.Header.Get("Content-Type"), body: string(b)}
	_ = json.Unmarshal(b, &rep.m)
	if bytes.Contains(b, []byte("null")) {
		w.t.Errorf("%s %s: a null in %s", method, path, b)
	}
	return rep
}

func (r v1Reply) sessions(t *testing.T, key string) []any {
	t.Helper()
	p, _ := r.m[key].(map[string]any)
	if key == "" {
		p = r.m
	}
	s, _ := p["sessions"].([]any)
	return s
}

func wantCode(t *testing.T, r v1Reply, code int) {
	t.Helper()
	if r.code != code {
		t.Fatalf("got %d, want %d: %s", r.code, code, r.body)
	}
	if code >= 400 && (r.ctype != "application/problem+json" || r.m["detail"] == "" || r.m["detail"] == nil) {
		t.Fatalf("not a Problem: %q %s", r.ctype, r.body)
	}
}

func TestV1ModelTableIsTheAllowlist(t *testing.T) {
	want := map[string]bool{}
	for _, full := range modelAliases {
		want[full] = true
	}
	got := map[string]bool{}
	for _, m := range v1ModelTable {
		got[m.ID] = true
	}
	if len(got) != len(v1ModelTable) || len(got) != len(want) {
		t.Fatalf("table %v, allowlist %v", got, want)
	}
	for id := range want {
		if !got[id] {
			t.Errorf("%s missing from the table", id)
		}
	}
}

func TestV1DefaultModelIsListed(t *testing.T) {
	s := &Server{cfg: &Config{}}
	t.Setenv("RC_MODEL", "claude-custom-pin")
	models, def := s.v1Models()
	if def != "claude-custom-pin" || models[len(models)-1] != (v1Model{"claude-custom-pin", "claude-custom-pin"}) {
		t.Errorf("%v %s", models, def)
	}
}

func TestV1Status(t *testing.T) {
	w := newV1World(t)
	w.mkproject("zeta", false)
	w.mkproject("alpha", true)
	w.mkproject("grp/inner", false)
	w.mkproject("_hidden", false)
	r := w.do("GET", "/status", "")
	wantCode(t, r, 200)
	var st struct {
		API          int
		Host, Build  string
		Login        string
		DefaultModel string `json:"default_model"`
		Models       []v1Model
		Settings     v1Settings
		Projects     []v1Project
	}
	if err := json.Unmarshal([]byte(r.body), &st); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range st.Projects {
		ids = append(ids, p.ID)
		if p.Sessions == nil || len(p.Sessions) != 0 {
			t.Errorf("%s sessions %v", p.ID, p.Sessions)
		}
	}
	if strings.Join(ids, ",") != "alpha,grp/inner,zeta" {
		t.Errorf("ids %v", ids)
	}
	if st.API != 1 || st.Host == "" || st.Build == "" || st.Login != "ok" || !modelListed(st.Models, st.DefaultModel) {
		t.Errorf("%+v", st)
	}
	if st.Projects[0].Git == nil || st.Projects[1].Git != nil || st.Projects[2].Git != nil {
		t.Errorf("git: %+v", st.Projects)
	}
	wantCode(t, w.do("GET", "/status?x=1", ""), 400)

	w.write("slow-auth", "", 0o644)
	w.s.st().login.invalidate()
	v1StatusBudget = 300 * time.Millisecond
	defer func() { v1StatusBudget = 4 * time.Second }()
	begin := time.Now()
	r = w.do("GET", "/status", "")
	wantCode(t, r, 200)
	if r.m["login"] != "unknown" || time.Since(begin) > 2*time.Second {
		t.Errorf("slow login: %v after %v", r.m["login"], time.Since(begin))
	}
	os.Remove(filepath.Join(w.root, "slow-auth"))
}

func TestV1LaunchStop(t *testing.T) {
	w := newV1World(t)
	w.mkproject("alpha", false)
	w.mkproject("grp/inner", false)
	w.mkproject("doomed", false)
	w.write("projects/doomed/.claude-dies", "Please log in\n", 0o644)
	launch := func(body string) v1Reply { return w.do("POST", "/launch", body) }

	wantCode(t, launch(`{"project":"alpha","model":"sonnet"}`), 400)
	wantCode(t, launch(`{"project":"alpha","extra":1}`), 400)
	wantCode(t, launch(`{"model":"claude-opus-5-6"}`), 400)
	wantCode(t, launch(`not json`), 400)
	wantCode(t, launch(`{"project":"nope"}`), 404)
	wantCode(t, w.do("POST", "/stop", `{"project":"alpha","kind":"remote"}`), 400)
	wantCode(t, w.do("POST", "/stop", `{"project":"alpha"}`), 400)

	r := launch(`{"project":"doomed"}`)
	wantCode(t, r, 409)
	if !strings.Contains(r.body, "Claude looks logged out") || !strings.Contains(r.body, "It said: Please log in") || w.s.hasSession(sessionName("doomed")) {
		t.Errorf("failed launch: %s", r.body)
	}

	r = launch(`{"project":"alpha","model":"claude-opus-5-6"}`)
	wantCode(t, r, 200)
	ss := r.sessions(t, "project")
	if r.m["changed"] != true || len(ss) != 1 {
		t.Fatalf("%s", r.body)
	}
	if s0 := ss[0].(map[string]any); s0["kind"] != "launcher" || s0["model"] != "claude-opus-5-6" {
		t.Errorf("session %v", s0)
	}
	r = launch(`{"project":"alpha","model":"claude-sonnet-5-6"}`)
	wantCode(t, r, 200)
	if r.m["changed"] != false || r.sessions(t, "project")[0].(map[string]any)["model"] != "claude-opus-5-6" {
		t.Errorf("second launch: %s", r.body)
	}
	st := w.do("GET", "/status", "")
	for _, p := range st.m["projects"].([]any) {
		if p.(map[string]any)["id"] == "alpha" && len(p.(map[string]any)["sessions"].([]any)) != 1 {
			t.Errorf("status: %s", st.body)
		}
	}

	r = w.do("POST", "/stop", `{"project":"alpha","kind":"desk"}`)
	wantCode(t, r, 200)
	if r.m["changed"] != false || len(r.sessions(t, "project")) != 1 {
		t.Errorf("desk stop touched the launcher session: %s", r.body)
	}
	r = w.do("POST", "/stop", `{"project":"alpha","kind":"launcher"}`)
	wantCode(t, r, 200)
	if r.m["changed"] != true || len(r.sessions(t, "project")) != 0 {
		t.Errorf("stop: %s", r.body)
	}
	r = w.do("POST", "/stop", `{"project":"alpha","kind":"launcher"}`)
	if r.code != 200 || r.m["changed"] != false {
		t.Errorf("second stop: %s", r.body)
	}
}

func TestV1LaunchesTakeTurnsAndShowStarting(t *testing.T) {
	w := newV1World(t)
	w.mkproject("grp/inner", false)
	var wg sync.WaitGroup
	changed := make([]any, 2)
	for i := range changed {
		wg.Add(1)
		go func() {
			defer wg.Done()
			changed[i] = w.do("POST", "/launch", `{"project":"grp/inner"}`).m["changed"]
		}()
	}
	sawStarting := false
	for range 25 {
		time.Sleep(100 * time.Millisecond)
		for _, p := range w.do("GET", "/status", "").m["projects"].([]any) {
			for _, s := range p.(map[string]any)["sessions"].([]any) {
				sawStarting = sawStarting || s.(map[string]any)["state"] == "starting"
			}
		}
	}
	wg.Wait()
	if (changed[0] == true) == (changed[1] == true) {
		t.Errorf("exactly one launch starts it: %v", changed)
	}
	if !sawStarting {
		t.Errorf("status never showed starting")
	}
	wantCode(t, w.do("POST", "/stop", `{"project":"grp/inner","kind":"launcher"}`), 200)
}

func TestV1CreateProject(t *testing.T) {
	w := newV1World(t)
	create := func(name string) v1Reply { return w.do("POST", "/projects", `{"name":"`+name+`"}`) }
	r := create("fresh")
	wantCode(t, r, 200)
	if r.m["changed"] != true || len(r.sessions(t, "project")) != 0 {
		t.Errorf("%s", r.body)
	}
	if _, err := os.Stat(filepath.Join(w.root, "projects", "fresh", "CLAUDE.md")); err != nil {
		t.Error(err)
	}
	if r = create("fresh"); r.code != 200 || r.m["changed"] != false {
		t.Errorf("again: %s", r.body)
	}
	w.write("projects/afile", "x", 0o644)
	wantCode(t, create("afile"), 409)
	wantCode(t, create("grp"), 409)
	wantCode(t, create("-bad"), 400)
	wantCode(t, w.do("POST", "/projects", `{"name":"a b"}`), 400)
	wantCode(t, w.do("POST", "/projects", `{}`), 400)
	if a, b := create("Fresh"), create("FRESH"); a.code != b.code {
		t.Errorf("case variants differ: %d %d", a.code, b.code)
	} else if a.code != 409 && a.code != 200 {
		t.Errorf("case variant: %d", a.code)
	}
	if w.do("GET", "/status", "").m["projects"] == nil {
		t.Error("no projects")
	}
}

func TestV1PutSettings(t *testing.T) {
	w := newV1World(t)
	wantCode(t, w.do("PUT", "/settings", `{}`), 400)
	wantCode(t, w.do("PUT", "/settings", `{"fork":null}`), 400)
	wantCode(t, w.do("PUT", "/settings", `{"fork":1}`), 400)
	wantCode(t, w.do("PUT", "/settings", `{"other":true}`), 400)
	r := w.do("PUT", "/settings", `{"fork":true}`)
	if r.code != 204 || r.body != "" {
		t.Fatalf("%d %q", r.code, r.body)
	}
	if r = w.do("PUT", "/settings", `{"worktree":true}`); r.code != 204 {
		t.Fatal(r.code)
	}
	got := w.do("GET", "/status", "").m["settings"]
	if m := got.(map[string]any); m["fork"] != true || m["worktree"] != true {
		t.Errorf("settings %v: a left-out member stays as it is", got)
	}
	w.do("PUT", "/settings", `{"fork":false,"worktree":false}`)
	got = w.do("GET", "/status", "").m["settings"]
	if m := got.(map[string]any); m["fork"] != false || m["worktree"] != false {
		t.Errorf("settings %v", got)
	}
}

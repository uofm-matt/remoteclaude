package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// filteredRepo is a project "repo" with one committed file, and the path a planted command
// would create.
func filteredRepo(t *testing.T) (s *Server, repo, ran string) {
	t.Helper()
	tmp := t.TempDir()
	repo, ran = filepath.Join(tmp, "repo"), filepath.Join(tmp, "ran")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "t")
		t.Setenv("GIT_"+who+"_EMAIL", "t@t")
	}
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "init", "-q")
	writeFile(t, filepath.Join(repo, "f"), "a")
	gitIn(t, repo, "add", "f")
	gitIn(t, repo, "commit", "-q", "-m", "init")
	return &Server{cfg: &Config{GitBin: "git", Parent: tmp, RootsFile: filepath.Join(tmp, "roots.json")}}, repo, ran
}

func gitIn(t *testing.T, repo string, args ...string) {
	t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
}

func plantFilter(t *testing.T, repo, ran, key string) {
	t.Helper()
	writeFile(t, filepath.Join(repo, ".git/info/attributes"), "f filter=x.y=z\n")
	gitIn(t, repo, "config", "filter.x.y=z."+key, "touch "+ran+"; cat")
	writeFile(t, filepath.Join(repo, "f"), "changed")
}

func notRun(t *testing.T, ran string) {
	t.Helper()
	if _, err := os.Stat(ran); err == nil {
		t.Error("a command from the repo's config ran")
	}
}

func TestStatusRunsNothingTheRepoNames(t *testing.T) {
	for _, key := range []string{"clean", "process"} {
		s, repo, ran := filteredRepo(t)
		plantFilter(t, repo, ran, key)
		gitIn(t, repo, "config", "core.fsmonitor", "touch "+ran+"; false")
		if s.gitState("repo") == nil {
			t.Fatal("no badge")
		}
		notRun(t, ran)
	}
}

func TestSnapshotRunsNoHookAndSkipsAFilteredRepo(t *testing.T) {
	t.Setenv("RC_SNAPSHOT", "1")
	s, repo, ran := filteredRepo(t)
	writeFile(t, filepath.Join(repo, ".git/hooks/reference-transaction"), "#!/bin/sh\ntouch "+ran+"\n")
	writeFile(t, filepath.Join(repo, "f"), "changed")
	if s.snapshot("repo") == "" {
		t.Fatal("no snapshot")
	}
	notRun(t, ran)
	plantFilter(t, repo, ran, "clean")
	if ref := s.snapshot("repo"); ref != "" {
		t.Errorf("snapshot of a repo with its own filter: %s", ref)
	}
	notRun(t, ran)
}

func TestActionsFromAnotherOriginAreRefused(t *testing.T) {
	s := &Server{cfg: &Config{Token: "t", SettingsFile: filepath.Join(t.TempDir(), "settings.json")}}
	get := func(header, value string) int {
		r := httptest.NewRequest(http.MethodGet, "http://localhost:8787/settings?name=nope", nil)
		r.AddCookie(&http.Cookie{Name: "rc_token", Value: "t"})
		if header != "" {
			r.Header.Set(header, value)
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	for _, h := range [][2]string{{"Sec-Fetch-Site", "same-site"}, {"Sec-Fetch-Site", "cross-site"}, {"Origin", "http://localhost:3000"}} {
		if code := get(h[0], h[1]); code != 403 {
			t.Errorf("%v: %d", h, code)
		}
	}
	for _, h := range [][2]string{{"", ""}, {"Sec-Fetch-Site", "same-origin"}, {"Sec-Fetch-Site", "none"}, {"Origin", "http://localhost:8787"}} {
		if code := get(h[0], h[1]); code != 200 {
			t.Errorf("%v: %d", h, code)
		}
	}
}

func TestPrintModeIsNoSession(t *testing.T) {
	for command, want := range map[string]bool{
		"claude -p summarize":                        true,
		"/x/claude --model m --print do it":          true,
		"claude --output-format json -p x":           true,
		"claude --dangerously-skip-permissions -p x": true,
		"claude":                     false,
		"claude --continue":          false,
		"claude explain the -p flag": false,
		strings.Join([]string{"claude", "--append-system-prompt", "use", "-p"}, " "): false,
	} {
		if got := isHeadless(command); got != want {
			t.Errorf("%q: %v", command, got)
		}
	}
}

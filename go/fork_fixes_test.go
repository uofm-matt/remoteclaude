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

func TestAnActionTakesMoreThanTheCookie(t *testing.T) {
	s := &Server{cfg: &Config{Token: "t", SettingsFile: filepath.Join(t.TempDir(), "settings.json")}}
	get := func(target, header string) int {
		r := httptest.NewRequest(http.MethodGet, "http://localhost:8787"+target, nil)
		r.AddCookie(&http.Cookie{Name: "rc_token", Value: "t"})
		if header != "" {
			r.Header.Set(header, "1")
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w.Code
	}
	for _, path := range []string{"/launch?proj=a", "/stop?proj=a", "/create?proj=a", "/addroot?path=/tmp", "/settings?name=fork"} {
		for _, target := range []string{path, path + "&token=wrong"} {
			if code := get(target, ""); code != 403 {
				t.Errorf("%s: %d", target, code)
			}
		}
	}
	if code := get("/settings?name=nope", "X-RC-Page"); code != 200 {
		t.Errorf("our page: %d", code)
	}
	if code := get("/settings?name=nope&token=t", ""); code != 200 {
		t.Errorf("a token in the address: %d", code)
	}
}

func TestStatusAndSnapshotReachNoFurtherThanTheRepo(t *testing.T) {
	t.Setenv("RC_SNAPSHOT", "1")
	s, repo, ran := filteredRepo(t)
	writeFile(t, filepath.Join(repo, ".git/config"), "[core]\n\trepositoryformatversion = 0\n[filter \"x\xff\"]\n\tclean = \"touch "+ran+"; cat\"\n[hook \"h\"]\n\tcommand = touch "+ran+"\n\tevent = reference-transaction\n")
	writeFile(t, filepath.Join(repo, ".git/info/attributes"), "f filter=x\xff\n")
	writeFile(t, filepath.Join(repo, "f"), "changed")
	if s.gitState("repo") == nil {
		t.Fatal("no badge")
	}
	notRun(t, ran)

	s, repo, ran = filteredRepo(t)
	gitIn(t, repo, "config", "hook.h.command", "touch "+ran)
	gitIn(t, repo, "config", "hook.h.event", "reference-transaction")
	writeFile(t, filepath.Join(repo, "f"), "changed")
	if s.snapshot("repo") == "" {
		t.Fatal("no snapshot")
	}
	notRun(t, ran)

	gitIn(t, repo, "config", "--remove-section", "hook.h") // the setup below would run it
	inner := filepath.Join(t.TempDir(), "inner")
	gitIn(t, repo, "clone", "-q", repo, inner)
	gitIn(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", inner, "s")
	gitIn(t, repo, "commit", "-q", "-m", "sub")
	gitIn(t, filepath.Join(repo, "s"), "config", "filter.z.clean", "touch "+ran+"; cat")
	writeFile(t, filepath.Join(repo, ".git/modules/s/info/attributes"), "f filter=z\n")
	writeFile(t, filepath.Join(repo, "s", "f"), "a")
	writeFile(t, filepath.Join(repo, "f"), "changed again")
	if ref := s.snapshot("repo"); ref != "" {
		t.Errorf("snapshot over a submodule's filter: %s", ref)
	}
	notRun(t, ran)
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

func TestGitIsNotRunWhenItsConfigCannotBeRead(t *testing.T) {
	t.Setenv("RC_SNAPSHOT", "1")
	s, repo, ran := filteredRepo(t)
	gitIn(t, repo, "config", "filter.z.clean", "touch "+ran+"; cat")
	writeFile(t, filepath.Join(repo, ".git/info/attributes"), "f filter=z\n")
	writeFile(t, filepath.Join(repo, "f"), "changed")
	shim := filepath.Join(t.TempDir(), "git")
	writeFile(t, shim, "#!/bin/sh\ncase \"$*\" in *--show-scope*) exit 129;; esac\nexec "+s.cfg.GitBin+" \"$@\"\n")
	if err := os.Chmod(shim, 0o700); err != nil {
		t.Fatal(err)
	}
	s.cfg.GitBin = shim
	if s.gitState("repo") != nil || s.snapshot("repo") != "" {
		t.Error("git was run")
	}
	notRun(t, ran)
}

func TestTheLocalAPIFollowsNoRedirect(t *testing.T) {
	w := newLoginWorld(t)
	api, err := newLocalAPI(w.cfg)
	if err != nil {
		t.Fatal(err)
	}
	asked := 0
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer elsewhere.Close()
	redirects := httptest.NewServer(http.RedirectHandler(elsewhere.URL, http.StatusTemporaryRedirect))
	defer redirects.Close()
	api.address = redirects.URL
	if _, err := api.pairing("POST", "rcd_x", map[string]string{"id_token": "secret"}, nil); err == nil {
		t.Error("no error")
	}
	if asked != 0 {
		t.Error("the redirect was followed")
	}
}

func TestGitThatIgnoresTheOverridesIsNotRun(t *testing.T) {
	t.Setenv("RC_SNAPSHOT", "1")
	s, repo, ran := filteredRepo(t)
	gitIn(t, repo, "config", "filter.z.clean", "touch "+ran+"; cat")
	writeFile(t, filepath.Join(repo, ".git/info/attributes"), "f filter=z\n")
	writeFile(t, filepath.Join(repo, "f"), "changed")
	shim := filepath.Join(t.TempDir(), "git")
	writeFile(t, shim, "#!/bin/sh\ncase \"$1\" in version) echo git version 2.30.2; exit;; esac\nunset GIT_CONFIG_COUNT\nexec "+s.cfg.GitBin+" \"$@\"\n")
	if err := os.Chmod(shim, 0o700); err != nil {
		t.Fatal(err)
	}
	s.cfg.GitBin = shim
	if s.gitState("repo") != nil || s.snapshot("repo") != "" {
		t.Error("git was run")
	}
	notRun(t, ran)
}

func TestASubmoduleCountsHoweverItIsListed(t *testing.T) {
	t.Setenv("RC_SNAPSHOT", "1")
	for _, how := range []string{"literal pathspecs", "removal staged"} {
		t.Run(how, func(t *testing.T) {
			s, repo, _ := filteredRepo(t)
			inner := filepath.Join(t.TempDir(), "inner")
			gitIn(t, repo, "clone", "-q", repo, inner)
			gitIn(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", "-q", inner, "s")
			gitIn(t, repo, "commit", "-q", "-m", "sub")
			writeFile(t, filepath.Join(repo, "f"), "changed")
			if how == "removal staged" {
				gitIn(t, repo, "rm", "-q", "--cached", "s")
			} else {
				t.Setenv("GIT_LITERAL_PATHSPECS", "1")
			}
			if ref := s.snapshot("repo"); ref != "" {
				t.Errorf("snapshot: %s", ref)
			}
		})
	}
}

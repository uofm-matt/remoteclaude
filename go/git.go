package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gitInfo is one project's branch and whether the tree has a change or an untracked file.
type gitInfo struct {
	B string `json:"b"`
	D bool   `json:"d"`
}

// git runs git against path's work tree with its output captured. --no-optional-locks keeps
// `git status` from taking index.lock and racing a desk `git add` or commit.
func (s *Server) git(ctx context.Context, path string, args ...string) (string, error) {
	argv := append([]string{"--no-optional-locks", "-C", path}, args...)
	cmd := exec.CommandContext(ctx, s.cfg.GitBin, argv...)
	cmd.Env = quietEnv(s.ownFilters(ctx, path))
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	return string(out), err
}

// git runs in every project folder on a /status poll, outside any claude permission prompt,
// so nothing that a repo's own config names may run then.
var noExec = [][2]string{
	{"core.fsmonitor", ""},
	{"core.hooksPath", os.DevNull},
	{"commit.gpgSign", "false"},
	{"submodule.recurse", "false"},
}

// ownFilters are the filters that path's own config defines, included files too. git runs
// them to tell whether a file changed. The user's own (git-lfs as usually installed) are left
// alone.
func (s *Server) ownFilters(ctx context.Context, path string) []string {
	cmd := exec.CommandContext(ctx, s.cfg.GitBin, "-C", path, "config", "--show-scope", "--name-only", "-z",
		"--get-regexp", `^filter\..*\.(clean|smudge|process)$`)
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output() // exit 1 is "none"
	var names []string
	fields := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		scope, key := fields[i], strings.TrimPrefix(fields[i+1], "filter.")
		if scope == "local" || scope == "worktree" {
			names = append(names, key[:strings.LastIndex(key, ".")])
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// quietEnv is the environment that overrides those settings. Not -c, which cannot carry a
// filter name with a "=" in it.
func quietEnv(filters []string) []string {
	off := slices.Clone(noExec)
	for _, name := range filters {
		for _, verb := range []string{"clean", "smudge", "process"} {
			off = append(off, [2]string{"filter." + name + "." + verb, ""})
		}
		off = append(off, [2]string{"filter." + name + ".required", "false"})
	}
	env := append(os.Environ(), "GIT_CONFIG_COUNT="+strconv.Itoa(len(off)))
	for i, kv := range off {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return env
}

func hasGitDir(path string) bool {
	return slices.ContainsFunc(lineage(realpathFull(path)), func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, ".git"))
		return err == nil
	})
}

// gitState is {branch, dirty} for proj's work tree, or nil when it is not a repo, git is
// missing or git hangs: the badge is dropped rather than blocking a /status worker.
func (s *Server) gitState(proj string) *gitInfo {
	path := s.projectDir(proj)
	// skip the fork when neither the directory nor a parent has a .git: about half of
	// ~/projects is not a repo
	if !hasGitDir(path) {
		return nil
	}
	timeout := time.Duration(envFloat("RC_GIT_STATUS_TIMEOUT", 3) * float64(time.Second))
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := s.git(ctx, path, "status", "--porcelain=v2", "--branch",
		"--ignore-submodules=dirty") // looking inside one would run its config
	if err != nil {
		return nil
	}
	info := &gitInfo{}
	for _, ln := range strings.Split(out, "\n") {
		if b, ok := strings.CutPrefix(ln, "# branch.head "); ok && info.B == "" {
			info.B = b
		}
		if ln != "" && !strings.HasPrefix(ln, "#") {
			info.D = true
		}
	}
	return info
}

// gitStates is {project: state} for every project that is a repo, fanned out and cached
// (RC_GIT_TTL) so dozens of repos do not refork git on every page load.
func (s *Server) gitStates(projs []string) map[string]*gitInfo {
	got := make([]*gitInfo, len(projs))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, p := range projs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			got[i] = s.st().git.get(p)
		}()
	}
	wg.Wait()
	out := map[string]*gitInfo{}
	for i, p := range projs {
		if got[i] != nil {
			out[p] = got[i]
		}
	}
	return out
}

// gitInit is `git init` for a new project, best effort: without git the directory and its
// CLAUDE.md still stand and the session launches anyway.
func (s *Server) gitInit(path string) {
	cmd := exec.Command(s.cfg.GitBin, "init", "-q")
	cmd.Dir = path
	_ = cmd.Run()
}

var snapWait = 30 * time.Second // for all of a snapshot

// snapshot is the opt-in (RC_SNAPSHOT) non-destructive checkpoint before a remote turn can
// touch the tree: the current tree and index parked as a stash commit under
// refs/rc-snapshots/. Recover with `git stash apply <ref>`. "" when off, clean or not a repo.
func (s *Server) snapshot(proj string) string {
	if os.Getenv("RC_SNAPSHOT") == "" {
		return ""
	}
	path := s.projectDir(proj)
	ctx, cancel := context.WithTimeout(context.Background(), snapWait) // a stalled mount must not hold a launch
	defer cancel()
	failed := func(out string, err error) string { // no ref was made, so none is reported
		said := err.Error()
		var exit *exec.ExitError
		if ctx.Err() != nil {
			said = "git did not finish in " + snapWait.String()
		} else if errors.As(err, &exit) {
			said = strings.TrimSpace(string(exit.Stderr) + out) // it names a merge's files on standard output
		}
		logEvent("snap", proj, "failed: "+said)
		return ""
	}
	if out, err := s.git(ctx, path, "rev-parse", "--is-inside-work-tree"); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && strings.Contains(string(exit.Stderr), "not a git repository (or any") { // of its parents either
			// only here: after a git that timed out this could wait on the same disk
			if _, err := os.Lstat(filepath.Join(path, ".git")); err != nil {
				return "" // and not a damaged one
			}
		}
		return failed(out, err)
	}
	if len(s.ownFilters(ctx, path)) > 0 {
		// unfiltered, a snapshot would store git-crypt's plaintext or LFS's bytes
		logEvent("snap", proj, "skipped: the repo's config has its own filter")
		return ""
	}
	sha, err := s.git(ctx, path, "stash", "create")
	if err != nil {
		return failed(sha, err)
	}
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return ""
	}
	ref := "refs/rc-snapshots/" + proj + "/" + strconv.FormatInt(time.Now().Unix(), 10)
	if out, err := s.git(ctx, path, "update-ref", "-m", "rc-snapshot "+proj, ref, sha); err != nil {
		return failed(out, err)
	}
	return ref
}

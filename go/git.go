package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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
	filters, hooks, err := s.ownNames(ctx, path)
	if err != nil {
		return "", err
	}
	cmd.Env = quietEnv(filters, hooks)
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

var goodGit sync.Map // the binaries that are new enough

var gitVersion = regexp.MustCompile(`^git version (\d+)\.(\d+)`)

// requireGit fails unless git says it is 2.31 or newer: an older one reads no GIT_CONFIG_COUNT,
// so it would run what it was told not to.
func (s *Server) requireGit(ctx context.Context) error {
	if _, ok := goodGit.Load(s.cfg.GitBin); ok {
		return nil
	}
	cmd := exec.CommandContext(ctx, s.cfg.GitBin, "version")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	var major, minor int
	if found := gitVersion.FindStringSubmatch(string(out)); found != nil {
		major, _ = strconv.Atoi(found[1])
		minor, _ = strconv.Atoi(found[2])
	}
	if major < 2 || major == 2 && minor < 31 {
		return errors.New("git 2.31 or newer is needed")
	}
	goodGit.Store(s.cfg.GitBin, true)
	return nil
}

// ownNames are the filters and hooks that path's own config defines, included files too. git
// runs the filters to tell whether a file changed. The user's own (git-lfs as usually
// installed) are left alone. An error when git cannot say: what to switch off is then unknown.
func (s *Server) ownNames(ctx context.Context, path string) (filters, hooks []string, err error) {
	if err := s.requireGit(ctx); err != nil { // here, because every git call in a project starts here
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, s.cfg.GitBin, "-C", path, "config", "--show-scope", "--name-only", "-z",
		"--get-regexp", `^(filter\..*\.(clean|smudge|process)|hook\..*\.(command|event))$`)
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), "LC_ALL=C") // in a UTF-8 locale a name that is not UTF-8 does not match
	out, err := cmd.Output()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) { // 1 is "none"
		return nil, nil, err
	}
	fields := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if scope := fields[i]; scope != "local" && scope != "worktree" {
			continue
		}
		section, rest, _ := strings.Cut(fields[i+1], ".")
		name := rest[:strings.LastIndex(rest, ".")]
		if section == "filter" {
			filters = append(filters, name)
		} else {
			hooks = append(hooks, name)
		}
	}
	slices.Sort(filters)
	slices.Sort(hooks)
	return slices.Compact(filters), slices.Compact(hooks), nil
}

// quietEnv is the environment that overrides those settings. Not -c, which cannot carry a
// filter name with a "=" in it.
func quietEnv(filters, hooks []string) []string {
	off := slices.Clone(noExec)
	for _, name := range hooks {
		off = append(off, [2]string{"hook." + name + ".enabled", "false"})
	}
	for _, name := range filters {
		for _, verb := range []string{"clean", "smudge", "process"} {
			off = append(off, [2]string{"filter." + name + "." + verb, ""})
		}
		off = append(off, [2]string{"filter." + name + ".required", "false"})
	}
	// no transport at all: a partial clone fetches what status is missing, by running what
	// its remote's settings name
	env := append(os.Environ(), "GIT_ALLOW_PROTOCOL=none", "GIT_NO_LAZY_FETCH=1",
		"GIT_LITERAL_PATHSPECS=0", // or ":/" would name a file
		"GIT_CONFIG_COUNT="+strconv.Itoa(len(off)))
	for i, kv := range off {
		n := strconv.Itoa(i)
		env = append(env, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
	}
	return env
}

// filteredOrNested is whether a snapshot of path would need a filter: its repo has one of its
// own, or a submodule, where another config applies that is not looked into.
func (s *Server) filteredOrNested(ctx context.Context, path string) (bool, error) {
	if filters, _, err := s.ownNames(ctx, path); err != nil || len(filters) > 0 {
		return len(filters) > 0, err
	}
	// the index, and the commit too: a submodule whose removal is staged is still looked at
	for _, listing := range [][]string{{"ls-files", "--stage", "-z", "--", ":/"}, {"ls-tree", "-r", "-z", "--full-tree", "HEAD"}} {
		entries, err := s.git(ctx, path, listing...)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(strings.Split(entries, "\x00"), func(entry string) bool { return strings.HasPrefix(entry, "160000 ") }) {
			return true, nil
		}
	}
	return false, nil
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
	if filtered, err := s.filteredOrNested(ctx, path); err != nil {
		return failed("", err)
	} else if filtered {
		// unfiltered, a snapshot would store git-crypt's plaintext or LFS's bytes
		logEvent("snap", proj, "skipped: the repo has a submodule or a filter of its own")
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

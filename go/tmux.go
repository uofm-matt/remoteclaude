package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

type tmuxResult struct {
	out  string
	code int   // the exit status, or -1 when tmux could not run
	err  error // set only when tmux could not run (not installed)
}

var tmuxPath struct {
	once sync.Once
	bin  string
}

// tmuxBin: RC_TMUX_BIN, else whatever is on PATH, else Homebrew's path (a service's minimal
// PATH has no /opt/homebrew/bin).
func (s *Server) tmuxBin() string {
	tmuxPath.once.Do(func() {
		bin := s.cfg.TmuxBin
		if p, err := exec.LookPath(bin); err == nil {
			tmuxPath.bin = p
		} else if bin == "tmux" {
			tmuxPath.bin = "/opt/homebrew/bin/tmux"
		} else {
			tmuxPath.bin = bin
		}
	})
	return tmuxPath.bin
}

// tmux is one control call with its chatter captured. Every -t it is given is exact-match:
// session commands take =name and pane commands take pane(), because a bare -t prefix-matches
// and would signal a sibling session.
func (s *Server) tmux(args ...string) tmuxResult {
	cmd := s.tmuxCmd(args)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = 10 * time.Second // a tmux server it started must not hold the pipe open
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return tmuxResult{out: out.String()}
	case errors.As(err, &ee):
		return tmuxResult{out: out.String(), code: ee.ExitCode()}
	default:
		return tmuxResult{out: out.String(), code: -1, err: err}
	}
}

// tmuxCmd leaves our own settings out of tmux's environment. The first call can start the tmux
// server, whose environment every later session gets, and an install.sh run in one would take
// them for the user's. What a session needs comes with -e.
func (s *Server) tmuxCmd(args []string) *exec.Cmd {
	cmd := exec.Command(s.tmuxBin(), args...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "RC_") })
	return cmd
}

// sessionName is rc-<proj>, with "/" turned into "+": a "/" is a tmux target metachar, and
// "+" cannot appear in a name segment, so it round-trips.
func sessionName(proj string) string { return "rc-" + strings.ReplaceAll(proj, "/", "+") }

// pane is the exact-match target for send-keys, capture-pane, set-option and list-panes.
func pane(sess string) string { return "=" + sess + ":" }

func (s *Server) hasSession(sess string) bool {
	return s.tmux("has-session", "-t", "="+sess).code == 0
}

// sessionProject is the project of a session called name. ok is false for one of another shape,
// which is not the launcher's, and whose name would go into the page.
func sessionProject(name string) (proj string, ok bool) {
	name, ok = strings.CutPrefix(name, "rc-")
	parts := strings.Split(name, "+") // a folder, or a category and a folder
	ok = ok && len(parts) < 3
	for _, part := range parts {
		ok = ok && nameRE.MatchString(part)
	}
	return strings.ReplaceAll(name, "+", "/"), ok
}

// runningSessions is the set of projects with a live rc-* session.
func (s *Server) runningSessions() map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(s.tmux("list-sessions", "-F", "#{session_name}").out, "\n") {
		if proj, ok := sessionProject(line); ok {
			out[proj] = true
		}
	}
	return out
}

// launcherPanes: the pid of what each launcher session runs, which is claude or the shell that
// started it.
func (s *Server) launcherPanes() map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(s.tmux("list-panes", "-a", "-F", "#{pane_pid} #{session_name}").out, "\n") {
		pid, sess, _ := strings.Cut(line, " ")
		if _, ok := sessionProject(sess); ok {
			out[pid] = true
		}
	}
	return out
}

// gracefulStop closes sess and reports whether it is actually gone. Ctrl-C twice, close
// together: claude's TUI answers one with "Press Ctrl-C again to exit" and stays up, while two
// 0.4 s apart exit it, and a clean exit lets it deregister from the relay (a kill-session
// leaves the app showing it connected for ~10 minutes). Wait for the pane to exit on its
// own, kill-session only as the fallback, then confirm.
func (s *Server) gracefulStop(sess string, wait time.Duration) bool {
	s.tmux("send-keys", "-t", pane(sess), "C-c")
	time.Sleep(300 * time.Millisecond)
	s.tmux("send-keys", "-t", pane(sess), "C-c")
	deadline := time.Now().Add(wait)
	for s.hasSession(sess) && time.Now().Before(deadline) {
		time.Sleep(250 * time.Millisecond)
	}
	if s.hasSession(sess) {
		s.tmux("kill-session", "-t", "="+sess)
	}
	return !s.hasSession(sess)
}

// newSession starts argv detached in tmux, letting tmux's own stderr reach the log. The session
// takes the folder tmux is called in: tmux would expand a # in one given with -c.
func (s *Server) newSession(dir string, args []string) bool {
	cmd := s.tmuxCmd(args)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run() == nil
}

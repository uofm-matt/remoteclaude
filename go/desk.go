package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// A process scan tells which projects have a claude the launcher did not start. It is cached
// (RC_DESK_TTL) because the phone polls /status every few seconds, and every pass forks ps and
// lsof.

const (
	kindUnknown = -1
	kindDesk    = 0
	kindRemote  = 1
)

type claudeProc struct {
	pid     int
	tty     string
	started string // as ps says it: with the pid it names one process, for a pid is used again
	cwd     string
	kind    int // kindDesk, kindRemote, or kindUnknown when ps would not say
}

// tool finds a helper binary. A service runs under a minimal PATH that omits /usr/sbin, so a
// bare "lsof" is not found; resolve it up front and fall back to the known places.
func tool(name string, fallbacks ...string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, p := range fallbacks {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return name
}

// runTool is a helper's stdout, tolerating a missing binary or a failing exit.
func runTool(bin string, args ...string) string {
	out, _ := exec.Command(bin, args...).Output()
	return string(out)
}

// psInC runs ps in the C locale, where a start time is always five words in one order.
func psInC(args ...string) string {
	cmd := exec.Command(tool("ps", "/bin/ps", "/usr/bin/ps"), args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, _ := cmd.Output()
	return string(out)
}

// splitWS is Python's str.split(None, n-1): at most n fields, the last keeping its inner
// whitespace.
func splitWS(s string, n int) []string {
	var out []string
	for len(out) < n-1 {
		s = strings.TrimLeftFunc(s, unicode.IsSpace)
		i := strings.IndexFunc(s, unicode.IsSpace)
		if i < 0 {
			break
		}
		out = append(out, s[:i])
		s = s[i:]
	}
	if s = strings.TrimLeftFunc(s, unicode.IsSpace); s != "" {
		out = append(out, s)
	}
	return out
}

// isRemote: whether a claude command line, as ps prints it, is a remote-control server, by the
// option (--remote-control or --rc) or the subcommand. ps joins the arguments with spaces, so a
// prompt or an option's value that only mentions the words looks much the same, and a plain stop
// would kill that desk session. The words therefore count only behind options known to end before
// them, and the subcommand only with nothing or an option behind it. Every other doubt ends as a
// desk session, which stays. A prompt that starts just like the subcommand ("rc --help says ...")
// is taken for it: ps shows no difference.
func isRemote(command string) bool {
	args := claudeArgs(command)
	for i := 0; i < len(args); i++ {
		name, _, _ := strings.Cut(args[i], "=")
		switch {
		case name == "--remote-control" || name == "--rc":
			return true
		case oneWordValue[args[i]]:
			i++
		case !oneWordValue[name] && !noValue[name]:
			after := strings.Join(args[i+1:], " ")
			return (args[i] == "remote-control" || args[i] == "rc") && nothingOrOption.MatchString(after)
		}
	}
	return false
}

// claudeArgs is what follows claude on a command line as ps prints it.
func claudeArgs(command string) []string {
	args := strings.Fields(command)
	// a claude that is a script runs as its interpreter's argument: /bin/sh /x/claude --model ...
	program := slices.IndexFunc(args, func(w string) bool { return filepath.Base(w) == "claude" })
	return args[min(max(program, 0)+1, len(args)):]
}

// isHeadless: whether claude runs in print mode, as a script or an agent starts it: no session
// to badge, to block a launch or to close. As in isRemote, the option counts only behind
// options known to end before it, so every doubt ends as a session.
func isHeadless(command string) bool {
	args := claudeArgs(command)
	for i := 0; i < len(args); i++ {
		name, _, _ := strings.Cut(args[i], "=")
		switch {
		case name == "-p" || name == "--print":
			return true
		case oneWordValue[args[i]]:
			i++
		case !oneWordValue[name] && !noValue[name]:
			return false
		}
	}
	return false
}

var nothingOrOption = regexp.MustCompile(`^($|--?[a-z])`)

// oneWordValue: options whose value is always there and never holds a space.
var oneWordValue = map[string]bool{
	"--model": true, "--fallback-model": true, "--permission-mode": true, "--effort": true, "--session-id": true,
	"--output-format": true, "--input-format": true,
}

// noValue: options without one.
var noValue = map[string]bool{
	"--continue": true, "-c": true, "--fork-session": true, "--dangerously-skip-permissions": true, "--verbose": true,
}

func procCwds(pids []string) map[string]string {
	cwds := map[string]string{}
	var unread []string
	for _, pid := range pids {
		link := "/proc/" + pid + "/cwd" // Linux reads the symlink; macOS falls to lsof
		if fi, err := os.Lstat(link); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			if target, err := os.Readlink(link); err == nil {
				cwds[pid] = target
			}
		} else {
			unread = append(unread, pid)
		}
	}
	if len(unread) == 0 {
		return cwds
	}
	owner := ""
	lsof := tool("lsof", "/usr/sbin/lsof", "/usr/bin/lsof")
	for _, ln := range strings.Split(runTool(lsof, "-a", "-d", "cwd", "-p", strings.Join(unread, ","), "-Fn"), "\n") {
		switch {
		case strings.HasPrefix(ln, "p"):
			owner = ln[1:]
		case strings.HasPrefix(ln, "n"):
			cwds[owner] = ln[1:]
		}
	}
	return cwds
}

// scanClaudes lists every live claude with its cwd and kind. One scan feeds every consumer
// (desk badge and takeover take the non-remote ones, the external-RC badge and stop the
// remote ones), so their idea of "a claude" cannot drift apart. At most three tool calls.
func scanClaudes() []claudeProc {
	me := strconv.Itoa(os.Getpid())
	var pids []string
	tty, started := map[string]string{}, map[string]string{}
	for _, ln := range strings.Split(psInC("-A", "-ww", "-o", "pid=", "-o", "ppid=", "-o", "tty=", "-o", "lstart=", "-o", "comm="), "\n") {
		f := splitWS(ln, 9)
		// ppid: our own `claude auth status` probe is not a session
		if len(f) == 9 && f[1] != me && filepath.Base(strings.TrimSpace(f[8])) == "claude" {
			pids = append(pids, f[0])
			tty[f[0]], started[f[0]] = f[2], strings.Join(f[3:8], " ")
		}
	}
	if len(pids) == 0 {
		return nil
	}
	remote, headless := map[string]bool{}, map[string]bool{}
	ps := tool("ps", "/bin/ps", "/usr/bin/ps")
	for _, ln := range strings.Split(runTool(ps, "-ww", "-o", "pid=", "-o", "command=", "-p", strings.Join(pids, ",")), "\n") {
		if f := splitWS(ln, 2); len(f) == 2 {
			remote[f[0]], headless[f[0]] = isRemote(f[1]), isHeadless(f[1])
		}
	}
	cwds := procCwds(pids)
	var out []claudeProc
	for _, pid := range pids {
		cwd, ok := cwds[pid]
		if !ok || headless[pid] {
			continue
		}
		n, err := strconv.Atoi(pid)
		if err != nil {
			continue
		}
		kind := kindUnknown
		if rc, listed := remote[pid]; listed {
			kind = kindDesk
			if rc {
				kind = kindRemote
			}
		}
		out = append(out, claudeProc{n, tty[pid], started[pid], cwd, kind})
	}
	return out
}

// sessionProcs: live claudes rooted in proj of the given kind, by a fresh scan. Scoped by
// cwd, so another project's sessions are never touched; one of unknown kind is in neither list.
func (s *Server) sessionProcs(proj string, kind int) []claudeProc {
	root := s.projectDir(proj)
	var out []claudeProc
	for _, p := range scanClaudes() {
		if p.kind == kind && (p.cwd == root || strings.HasPrefix(p.cwd, root+"/")) {
			out = append(out, p)
		}
	}
	return out
}

// relProject is the project a cwd below the parent belongs to: "group/name" when the first
// segment is a category, else the first segment.
func (s *Server) relProject(rel string) string {
	parts := strings.Split(rel, "/")
	if s.cfg.Groups[parts[0]] && len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// badged: projects with a live desk (remote=false) or remote-control (remote=true) claude
// rooted in them, named as projects() names them. An unknown kind shows as desk: hiding it
// would let a launch start a second session.
func (s *Server) badged(remote bool) []string {
	roots := s.extraRoots()
	parent := s.cfg.Parent + "/"
	seen := map[string]bool{}
	for _, p := range s.st().desk.get(struct{}{}) {
		if (p.kind == kindRemote) != remote {
			continue
		}
		matched := false
		for _, r := range roots {
			if rest, ok := strings.CutPrefix(p.cwd, r.path+"/"); ok {
				seen[r.label+"/"+strings.SplitN(rest, "/", 2)[0]] = true
				matched = true
				break
			}
		}
		if !matched {
			if rest, ok := strings.CutPrefix(p.cwd, parent); ok {
				seen[s.relProject(rest)] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func processAlive(pid int) bool {
	return syscall.Kill(pid, 0) != syscall.ESRCH
}

// signalSame sends sig to each process that is still the one the scan saw, and returns those it
// reached.
// An id that changes hands between ps and the signal still gets it: macOS has no way around that.
func signalSame(procs []claudeProc, sig syscall.Signal) []claudeProc {
	if len(procs) == 0 {
		return nil
	}
	pids := make([]string, len(procs))
	for i, p := range procs {
		pids[i] = strconv.Itoa(p.pid)
	}
	now := map[string]string{}
	for _, ln := range strings.Split(psInC("-o", "pid=", "-o", "lstart=", "-p", strings.Join(pids, ",")), "\n") {
		if f := strings.Fields(ln); len(f) == 6 {
			now[f[0]] = strings.Join(f[1:], " ")
		}
	}
	var same []claudeProc
	for i, p := range procs {
		if p.started != "" && now[pids[i]] == p.started && syscall.Kill(p.pid, sig) == nil {
			same = append(same, p)
		}
	}
	return same
}

// killProcs: SIGTERM, wait, SIGKILL any straggler. Graceful so each claude flushes its
// transcript and deregisters before dying, and the thread stays resumable. It returns those the
// first signal reached.
func killProcs(procs []claudeProc) []claudeProc {
	procs = signalSame(procs, syscall.SIGTERM)
	alive := func(p claudeProc) bool { return processAlive(p.pid) }
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && slices.ContainsFunc(procs, alive) {
		time.Sleep(150 * time.Millisecond)
	}
	signalSame(procs, syscall.SIGKILL)
	return procs
}

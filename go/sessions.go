package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Session policy: pre-accept the workspace trust dialog, decide resume or fresh, spawn into
// tmux and prove the session came up, and report what is live. launch is one long function on
// purpose: its steps share their decisions (resuming, the fresh-relaunch fallback) in an order
// that must hold, one project at a time.

// ----- the trust dialog -----

// ordObj is a JSON object that keeps its keys in file order and every value byte for byte,
// so editing ~/.claude.json changes one entry and nothing else.
type ordObj struct {
	keys []string
	vals map[string]json.RawMessage
}

func parseOrdObj(b []byte) (*ordObj, bool) {
	if !json.Valid(b) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, false
	}
	o := &ordObj{vals: map[string]json.RawMessage{}}
	for dec.More() {
		tok, err := dec.Token()
		key, isStr := tok.(string)
		if err != nil || !isStr {
			return nil, false
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return nil, false
		}
		o.set(key, raw)
	}
	return o, true
}

func (o *ordObj) set(key string, raw json.RawMessage) {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = raw
}

func (o *ordObj) bytes() []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(o.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes()
}

// child is the object under key, or a new empty one when the key is absent. ok is false when
// the key holds something that is not an object.
func (o *ordObj) child(key string) (*ordObj, bool) {
	raw, present := o.vals[key]
	if !present {
		return &ordObj{vals: map[string]json.RawMessage{}}, true
	}
	return parseOrdObj(raw)
}

// ensureTrusted pre-accepts the workspace trust dialog for the project dir. `claude
// remote-control` refuses to start in an untrusted dir, exiting 1 before it registers with
// the relay, so the phone tap would silently do nothing. The file is replaced atomically and
// only when the flag is missing, to avoid racing claude's own frequent writes to it.
func (s *Server) ensureTrusted(proj string) {
	st := s.st()
	st.trustMu.Lock()
	defer st.trustMu.Unlock()
	file := realpathFull(filepath.Join(s.cfg.Home, ".claude.json")) // a linked one stays a link
	b, err := os.ReadFile(file)
	if err != nil {
		if !os.IsNotExist(err) {
			logEvent("trust", proj, "skip: "+err.Error())
		}
		return // no ~/.claude.json yet: nothing to pre-trust
	}
	top, ok := parseOrdObj(b)
	var projects, entry *ordObj
	if ok {
		projects, ok = top.child("projects")
	}
	if ok {
		entry, ok = projects.child(s.projectDir(proj))
	}
	if !ok {
		logEvent("trust", proj, "skip: unreadable or unexpected ~/.claude.json")
		return
	}
	if raw, has := entry.vals["hasTrustDialogAccepted"]; has {
		var v any
		if json.Unmarshal(raw, &v) == nil && truthy(v) {
			return
		}
	}
	if _, has := entry.vals["allowedTools"]; !has {
		entry.set("allowedTools", json.RawMessage("[]"))
	}
	if _, has := entry.vals["mcpServers"]; !has {
		entry.set("mcpServers", json.RawMessage("{}"))
	}
	entry.set("hasTrustDialogAccepted", json.RawMessage("true"))
	projects.set(s.projectDir(proj), entry.bytes())
	top.set("projects", projects.bytes())
	var out bytes.Buffer
	if err := json.Indent(&out, top.bytes(), "", "  "); err != nil {
		logEvent("trust", proj, "skip write: "+err.Error())
		return
	}
	if err := writeAtomic(file, ".claude.json.rc", out.Bytes()); err != nil {
		logEvent("trust", proj, "skip write: "+err.Error())
	}
}

// ----- building the claude command -----

// rcName is the Remote Control session name the app shows, host-prefixed so a session's Mac
// origin is visible in the app's own list.
func rcName(proj string) string { return hostName() + "/" + proj }

// freshCmd: same-dir uses the top-level flag form, which starts a local-first session whose
// phone-driven turns land in a normal desk-resumable transcript (the `remote-control`
// subcommand births relay-only threads nothing can reopen). worktree and session keep the
// subcommand form. --model is a global flag, so it precedes the subcommand.
func (s *Server) freshCmd(proj, model string) []string {
	if model == "" {
		model = s.model()
	}
	claude, mflag := s.cfg.ClaudeBin, []string{"--model", model}
	sp := s.spawn()
	if sp == "same-dir" {
		return append(append([]string{claude}, mflag...), "--remote-control", rcName(proj))
	}
	return append(append([]string{claude}, mflag...), "remote-control", "--name", rcName(proj), "--spawn", sp)
}

// launchCmd is the claude invocation for proj and whether it resumes. Resume is the
// top-level `--continue --remote-control` form, only for same-dir; the fork switch adds
// --fork-session; --model pins the model on resume too (resume otherwise keeps the thread's
// last one). Otherwise launch fresh.
func (s *Server) launchCmd(proj, model string) ([]string, bool) {
	res := s.resume()
	if (res == "continue" || res == "fork") && s.spawn() == "same-dir" {
		if model == "" {
			model = s.model()
		}
		cmd := []string{s.cfg.ClaudeBin, "--model", model, "--continue"}
		if res == "fork" {
			cmd = append(cmd, "--fork-session")
		}
		return append(cmd, "--remote-control", rcName(proj)), true
	}
	return s.freshCmd(proj, model), false
}

var (
	nonAlnum   = regexp.MustCompile(`[^A-Za-z0-9]`)
	entrypoint = regexp.MustCompile(`"entrypoint":"(cli|claude-vscode)"`)
)

// hasDeskThread: is anything locally resumable? Desk and flag-form sessions write transcripts
// with entrypoint "cli" or "claude-vscode"; phone-born relay-only sessions leave "sdk-cli"
// mirrors that --continue refuses. Deciding up front skips a doomed resume whose death could
// land after the spawn window and read as a phantom "launched". Only the first 256 KiB of each
// transcript is read: the field is in the first records, and transcripts reach hundreds of MB.
func (s *Server) hasDeskThread(proj string) bool {
	dir := filepath.Join(s.cfg.Home, ".claude", "projects", nonAlnum.ReplaceAllString(s.projectDir(proj), "-"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		buf := make([]byte, 262144)
		n, _ := f.Read(buf)
		f.Close()
		if entrypoint.Match(buf[:n]) {
			return true
		}
	}
	return false
}

// ----- spawning -----

// loginWords are whole words: a folder called authors-site is not a login problem.
var loginWords = regexp.MustCompile(`\b((un|o)?auth(enticat\w*|ori[sz]\w*)?|logged out|log in|login|credentials?)\b`)

// saidMark stands between what the launcher makes of a death and the line claude left.
const saidMark = "; it said: "

// deathReason is why a just-launched session died, read from its dead pane. The guess at the
// cause never replaces the line itself, which may be about something else.
func (s *Server) deathReason(sess string) string {
	// -J: a pane is 80 columns wide, and the last piece of a wrapped error says little
	out := s.tmux("capture-pane", "-t", pane(sess), "-pJS", "-50").out
	lines := strings.Split(out, "\n")
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if ln := strings.TrimSpace(lines[i]); ln != "" && !strings.HasPrefix(ln, "Pane is dead") {
			last = ln
			break
		}
	}
	low := strings.ToLower(last)
	if r := []rune(last); len(r) > 80 {
		last = string(r[:80])
	}
	switch {
	case last == "":
		return "exited immediately"
	case strings.Contains(low, "trust"):
		return "untrusted dir" + saidMark + last
	case loginWords.MatchString(low):
		return "login expired — run `claude /login` on the Mac" + saidMark + last
	}
	return last
}

// how far up from the bottom of a pane a dialog's last line and its whole body may reach
const footerLines, dialogLines = 3, 8

// settlePrompt answers a known interactive prompt in the freshly spawned session. Claude can
// survive the liveness window stuck at a prompt the phone never sees, so the tap would read
// "launched" while the session never registers. "" when there is no prompt or it was answered;
// a death reason for an unknown confirm-style prompt (fail loudly, never phantom-succeed).
// A dialog takes the place of the input box, so it is looked for at the bottom of the pane
// only: a resumed thread may well show these words higher up.
func (s *Server) settlePrompt(sess, proj string) string {
	var dialog []string
	for _, ln := range strings.Split(s.tmux("capture-pane", "-t", pane(sess), "-p").out, "\n") {
		if ln = strings.TrimSpace(ln); ln != "" {
			dialog = append(dialog, ln)
		}
	}
	dialog = dialog[max(0, len(dialog)-dialogLines):]
	footer := dialog[max(0, len(dialog)-footerLines):]
	// product policy: the owner's standing "never compact, always full resume" choice
	if strings.Contains(strings.Join(dialog, "\n"), "Resume from summary") {
		s.tmux("send-keys", "-t", pane(sess), "Down", "Enter")
		logEvent("launch", proj, "auto-confirmed FULL resume")
		return ""
	}
	if strings.Contains(strings.Join(footer, "\n"), "Enter to confirm") {
		first := dialog[0]
		if r := []rune(first); len(r) > 60 {
			first = string(r[:60])
		}
		return "stuck at interactive prompt: " + first
	}
	return ""
}

func (s *Server) paneDead(sess string) bool {
	// one line per pane, should someone split it
	return !slices.Contains(strings.Fields(s.tmux("list-panes", "-t", pane(sess), "-F", "#{pane_dead}").out), "0")
}

// closeDead closes a session whose claude is gone, and says why it died.
func (s *Server) closeDead(sess string) string {
	reason := s.deathReason(sess)
	s.tmux("kill-session", "-t", "="+sess)
	return reason
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellJoin quotes argv for the shell tmux hands it to.
func shellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if out[i] = a; !plainWord.MatchString(a) {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

// spawn starts cmd detached in tmux, rooted in proj. "" if it is still alive after the
// startup window, else the death reason (and the session is killed). RC dies within ~2 s on
// any startup error (untrusted dir, expired login, nothing to --continue); remain-on-exit
// holds the dead pane so deathReason can read why.
func (s *Server) spawn1(sess, proj string, cmd, envOpts []string) string {
	args := append([]string{"new-session", "-d", "-s", sess}, envOpts...)
	args = append(args, shellJoin(cmd))
	// in the same tmux call, so a command that exits at once still leaves its pane to read
	args = append(args, ";", "set-option", "-t", pane(sess), "remain-on-exit", "on")
	if !s.newSession(s.projectDir(proj), args) { // nonzero: the name is taken, bail
		return "tmux new-session failed"
	}
	time.Sleep(3 * time.Second)
	if s.paneDead(sess) {
		return s.closeDead(sess)
	}
	if reason := s.settlePrompt(sess, proj); reason != "" {
		s.tmux("kill-session", "-t", "="+sess)
		return reason
	}
	s.tmux("set-option", "-t", pane(sess), "remain-on-exit", "off")
	if s.paneDead(sess) { // since the first look; its dead pane would count as live for good
		return s.closeDead(sess)
	}
	return ""
}

// sessionEnv is the -e pairs a spawned session carries. RC_REMOTE and RC_PROJECT tag it so
// the state hook fires for remote sessions only; PATH goes in per session because tmux
// sessions inherit the tmux server's environment, set by whoever started it first.
func (s *Server) sessionEnv(sess, proj string) []string {
	path := os.Getenv("PATH")
	if path == "" {
		path = "/usr/bin:/bin"
	}
	pairs := [][2]string{
		{"RC_REMOTE", sess},
		{"RC_PROJECT", proj},
		{"RC_SHARE_DIR", s.cfg.Share},
		{"PATH", filepath.Join(s.cfg.Home, ".local", "bin") + ":" + path},
	}
	if dir := os.Getenv("RC_STATE_DIR"); dir != "" {
		pairs = append(pairs, [2]string{"RC_STATE_DIR", dir})
	}
	var out []string
	for _, p := range pairs {
		out = append(out, "-e", p[0]+"="+p[1])
	}
	return out
}

// liveKind is which live session proj already has ("tmux", "desk", "extrc") or "", matched by
// cwd. tmux is a live check; the process scan is force-freshed so a just-died one cannot block.
func (s *Server) liveKind(proj string) string {
	if s.hasSession(sessionName(proj)) {
		return "tmux"
	}
	s.st().desk.invalidate()
	// desk before extrc to match the picker badge (desk beats ext), so kind agrees with the x
	if contains(s.badged(false), proj) {
		return "desk"
	}
	if contains(s.badged(true), proj) {
		return "extrc"
	}
	return ""
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// launchNow is launch for the old routes, where a second launch that finds the first one's
// session starting is "already" at once, even if the first then fails.
func (s *Server) launchNow(proj, model string) (string, string) {
	st := s.st()
	st.mu.Lock()
	starting := st.launching[proj]
	st.mu.Unlock()
	if starting {
		return "already", "tmux"
	}
	defer s.lockProject(proj)()
	return s.launch(proj, model)
}

// launch is idempotent: a project never gets a second session. If one is live in any form
// (tmux, external RC, desk) it is ("already", kind) and nothing starts. Desk and external
// sessions are never killed here. model pins this session's model. The caller holds the
// project's lock.
func (s *Server) launch(proj, model string) (string, string) {
	if kind := s.liveKind(proj); kind != "" {
		return "already", kind
	}
	st := s.st()
	st.mu.Lock()
	st.launching[proj] = true
	st.mu.Unlock()
	defer func() {
		st.mu.Lock()
		delete(st.launching, proj)
		st.mu.Unlock()
	}()

	sess := sessionName(proj)
	s.forgetStates(proj)
	s.ensureTrusted(proj)
	if snap := s.snapshot(proj); snap != "" {
		logEvent("snap", proj, snap)
	}
	envOpts := s.sessionEnv(sess, proj)
	cmd, resuming := s.launchCmd(proj, model)
	if resuming && !s.hasDeskThread(proj) {
		// brand-new or phone-born: no --continue thread, so skip the doomed resume
		logEvent("resume", proj, "no desk thread; fresh launch")
		cmd, resuming = s.freshCmd(proj, model), false
	}
	reason := s.spawn1(sess, proj, cmd, envOpts)
	if reason != "" && resuming {
		// resume exits 1 with no thread; fall back to fresh, logging the real death reason
		logEvent("resume", proj, "fresh relaunch after: "+reason)
		reason = s.spawn1(sess, proj, s.freshCmd(proj, model), envOpts)
	}
	if reason != "" {
		return "failed", reason
	}
	return "launched", ""
}

// stop closes proj's session however it was started. A launcher tmux session is stopped
// gracefully (double SIGINT, kill-session only as the fallback, then confirmed). With none,
// it falls through to an external remote-control session and kills it. A desk claude is never
// reaped here: that stays the explicit desk x. "idle" when there is nothing to close.
func (s *Server) stop(proj string) (string, string) {
	defer s.lockProject(proj)()
	sess := sessionName(proj)
	if s.hasSession(sess) {
		if s.gracefulStop(sess, time.Duration(s.cfg.StopWait*float64(time.Second))) {
			s.forgetStates(proj)
			s.st().desk.invalidate() // else its cached scan now badges as extrc
			return "stopped", ""
		}
		return "failed", "still alive after SIGINT and kill-session"
	}
	return s.pidStop(proj, kindRemote, "stopext")
}

// deskStop is the x on a desk-badged row: close the project's desk claude. Kept apart from
// stop on purpose, since reaping the user's own desktop session is always an explicit action.
func (s *Server) deskStop(proj string) (string, string) {
	return s.pidStop(proj, kindDesk, "stopdesk")
}

func (s *Server) pidStop(proj string, kind int, event string) (string, string) {
	procs := s.sessionProcs(proj, kind)
	// after the scan, so a session started meanwhile is known. A link can make one folder two
	// projects, and then the other one's session is in this folder too.
	panes := s.launcherPanes()
	procs = slices.DeleteFunc(procs, func(p claudeProc) bool { return panes[strconv.Itoa(p.pid)] || panes[p.parent] })
	killProcs(procs)
	if len(procs) > 0 {
		names := make([]string, len(procs))
		for i, p := range procs {
			names[i] = strconv.Itoa(p.pid)
		}
		logEvent(event, proj, strings.Join(names, ","))
	}
	s.st().desk.invalidate()
	if len(procs) > 0 {
		return "stopped", ""
	}
	return "idle", ""
}

// ----- routes -----

// sessionVerb is /launch and /stop. Without json=1 the answer is the page.
func (s *Server) sessionVerb(w http.ResponseWriter, r *http.Request, q url.Values) {
	path := r.URL.Path
	proj := q.Get("proj")
	// a session outlives its project's folder, and must still be closable
	if known := contains(s.projects(), proj) || path == "/stop" && s.runningSessions()[proj]; !known {
		s.jsonError(w, r, 404, "unknown project", false, nil)
		return
	}
	var status, reason, wantModel string
	if path == "/stop" {
		if q.Get("desk") == "1" { // x on a desk-badged row
			status, reason = s.deskStop(proj)
		} else { // tmux or, failing that, an external RC session, never desk
			status, reason = s.stop(proj)
		}
	} else {
		wantModel = q.Get("model") // optional per-launch model; "" means the pin
		if model, ok := s.resolveModel(wantModel); ok {
			status, reason = s.launchNow(proj, model)
		} else { // never pass an unrecognized value through to argv
			status, reason = "failed", unknownModelReason(wantModel)
		}
	}
	logEvent(path[1:], proj, status)
	if q.Get("json") != "1" {
		s.send(w, r, 200, s.renderPage(), sendOpts{})
		return
	}
	payload := map[string]any{"status": status, "proj": proj}
	switch {
	case status == "already": // launch's reason is the live kind
		payload["kind"] = reason
		if wantModel != "" { // a live session's model is never changed by an "already"
			payload["note"] = "model not applied; /stop then /launch to switch"
		}
	case reason != "":
		payload["reason"] = reason
	}
	s.jsonOut(w, 200, payload)
}

// create makes the project, then launches it on the picked model: one tap on "+ new". A bad
// model is refused before anything is made on disk.
func (s *Server) create(w http.ResponseWriter, r *http.Request, q url.Values) {
	proj, wantModel := q.Get("proj"), q.Get("model")
	model, ok := s.resolveModel(wantModel)
	if !ok {
		logEvent("create", proj, "failed")
		s.jsonOut(w, 200, map[string]any{"status": "failed", "proj": proj, "reason": unknownModelReason(wantModel)})
		return
	}
	status, reason := s.createProject(proj)
	logEvent("create", proj, status)
	payload := map[string]any{"status": status, "proj": proj}
	if reason != "" {
		payload["reason"] = reason
	}
	// nothing launches for an existing project, as with /launch's "already"
	if status == "exists" && wantModel != "" {
		payload["note"] = "model not applied; the project already exists"
	}
	if status == "created" {
		lstatus, lreason := s.launchNow(proj, model)
		logEvent("launch", proj, lstatus)
		payload["launch"] = lstatus
		if lreason != "" {
			payload["launch_reason"] = lreason
		}
	}
	s.jsonOut(w, 200, payload)
}

// addRoot registers a project root at runtime (the "+ root" control). The path rides in the
// query, so a refusal logs only the outcome, never the URL.
func (s *Server) addRoot(w http.ResponseWriter, r *http.Request, q url.Values) {
	path := q.Get("path")
	status, reason := s.addRootPath(path)
	logEvent("addroot", dashIfEmpty(strings.TrimSpace(path)), status)
	payload := map[string]any{"status": status}
	if reason != "" {
		payload["reason"] = reason
	}
	s.jsonOut(w, 200, payload)
}

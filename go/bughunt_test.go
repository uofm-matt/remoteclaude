package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestIsRemoteReadsTheArgumentsNotThePrompt(t *testing.T) {
	for _, command := range []string{
		"claude --remote-control host/proj",
		"/bin/sh /opt/bin/claude --model claude-sonnet-5-6 --remote-control host/proj",
		"/opt/bin/claude --model claude-sonnet-5-6 --continue --remote-control host/proj",
		"claude --continue --remote-control",
		"claude --rc",
		"claude --remote-control=name",
		"claude remote-control",
		"claude rc --spawn worktree",
		"claude --model claude-opus-5-6 remote-control --continue",
		"claude --dangerously-skip-permissions remote-control",
		"claude --model m --continue --fork-session --remote-control host/proj",
		"claude --model=opus remote-control --name x",
	} {
		if !isRemote(command) {
			t.Error("a remote session counts as desk:", command)
		}
	}
	for _, command := range []string{
		"", "claude", "claude --continue", "/bin/sh /opt/bin/claude fix the remote-control page", "claude fix the remote-control page",
		"claude explain what --remote-control does", "claude rc files are a mess",
		"claude remote-control is broken", "claude --model", "claude --model opus",
		"claude --continue document the --rc flag", "claude --verbose explain --rc", "claude -- --rc",
		"claude --dangerously-skip-permissions explain what --remote-control does",
		"claude --name rc", "claude --name remote-control --continue", "claude --system-prompt remote-control",
		"claude --system-prompt=describe remote-control", "claude --system-prompt=describe --rc",
		"claude --system-prompt=use -c remote-control", "claude --name --rc",
		"claude rc - explain this file", "claude -c remote-control -- what is it",
	} {
		if isRemote(command) {
			t.Error("a desk session counts as remote:", command)
		}
	}
}

func TestAClientThatStopsIsDropped(t *testing.T) {
	was := stallTimeout
	stallTimeout = 500 * time.Millisecond
	share, _ := filepath.EvalSymlinks(t.TempDir())
	const size = 64 << 20
	big, err := os.Create(filepath.Join(share, "big.bin"))
	if err != nil || big.Truncate(size) != nil || big.Close() != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(&Server{cfg: &Config{Token: "t", Share: share}})
	t.Cleanup(func() { ts.Close(); stallTimeout = was }) // Close waits for the handlers
	send := func(head string) net.Conn {
		t.Helper()
		c, err := net.Dial("tcp", ts.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.WriteString(c, head+" HTTP/1.1\r\nHost: x\r\n"); err != nil {
			t.Fatal(err)
		}
		return c
	}
	for _, head := range []string{"GET /version", "GET /?token=wrong", "PUT /files/x?token=wrong", "DELETE /files/x?token=t"} {
		c := send(head)
		_, _ = io.WriteString(c, "Content-Length: 5\r\n\r\n")
		if _, err := io.ReadAll(c); err != nil {
			t.Errorf("%s with a body that never comes: %v", head, err)
		}
	}

	// one that takes nothing: what the buffers hold arrives, and then the connection ends
	c := send("GET /files/big.bin?token=t")
	_, _ = io.WriteString(c, "\r\n")
	time.Sleep(4 * stallTimeout)
	if n, _ := io.Copy(io.Discard, c); n >= size {
		t.Error("the whole file was still sent to a client that had stopped")
	}
	// one that is slow and keeps going gets all of it, long after one stallTimeout
	c = send("GET /files/big.bin?token=t")
	_, _ = io.WriteString(c, "Connection: close\r\n\r\n")
	var n int64
	for err = nil; err == nil; time.Sleep(stallTimeout / 5) {
		var m int64
		m, err = io.CopyN(io.Discard, c, size/8)
		n += m
	}
	if n < size {
		t.Errorf("a slow client got %d bytes: %v", n, err)
	}
}

func TestAStopWaitsForTheLaunchItMeets(t *testing.T) {
	w := newV1World(t)
	w.mkproject("alpha", false)
	launched := make(chan string)
	go func() {
		status, reason := w.s.launchNow("alpha", "")
		launched <- status + reason
	}()
	starting := func() bool {
		st := w.s.st()
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.launching["alpha"]
	}
	for !starting() {
		time.Sleep(5 * time.Millisecond)
	}
	if status, kind := w.s.launchNow("alpha", ""); status != "already" || kind != "tmux" {
		t.Error("a second launch meanwhile:", status, kind)
	}
	if status, reason := w.s.stop("alpha"); status != "stopped" {
		t.Error("stop:", status, reason)
	}
	if got := <-launched; got != "launched" {
		t.Error("launch:", got)
	}
	if w.s.hasSession(sessionName("alpha")) {
		t.Error("the session outlived a stop that was answered")
	}
}

func TestALaunchInAFolderAndWithAProgramOfAnyName(t *testing.T) {
	w := newV1World(t)
	w.s.cfg.Parent = filepath.Join(w.root, "pro jects #S #{pid} #[b]")
	dir := filepath.Join(w.s.cfg.Parent, "alpha")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(w.root, "it's claude")
	if err := os.Rename(w.s.cfg.ClaudeBin, bin); err != nil {
		t.Fatal(err)
	}
	w.s.cfg.ClaudeBin = bin
	if status, reason := w.s.launchNow("alpha", ""); status != "launched" {
		t.Fatal(status, reason)
	}
	if got := strings.TrimSpace(w.s.tmux("display-message", "-p", "-t", pane(sessionName("alpha")), "#{pane_current_path}").out); got != dir {
		t.Errorf("it runs in %q, not in %q", got, dir)
	}
}

func TestTheTrustOfALinkedConfigGoesThroughTheLink(t *testing.T) {
	home := t.TempDir()
	s := &Server{cfg: &Config{Home: home, Parent: filepath.Join(home, "p")}}
	kept := filepath.Join(home, "dotfiles.json")
	if err := os.WriteFile(kept, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".claude.json")
	if err := os.Symlink(kept, link); err != nil {
		t.Fatal(err)
	}
	s.ensureTrusted("proj")
	if _, err := os.Readlink(link); err != nil {
		t.Error("the link became a file")
	}
	if got, _ := os.ReadFile(kept); !strings.Contains(string(got), "hasTrustDialogAccepted") {
		t.Errorf("the file behind it holds %s", got)
	}
}

func TestSettingsThatDoNotSayWhatTheySeem(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	if err := os.Mkdir(filepath.Join(root, "Disk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("Disk", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RC_TMUX_BIN", "") // as install.sh writes it when it finds none
	t.Setenv("RC_SHARE_DIR", filepath.Join(root, "link", "later"))
	cfg := loadConfig()
	if cfg.TmuxBin != "tmux" {
		t.Errorf("tmux is %q", cfg.TmuxBin)
	}
	if want := filepath.Join(root, "Disk", "later"); cfg.Share != want {
		t.Errorf("a share that is made later is %q, not %q", cfg.Share, want)
	}
	later := filepath.Join(root, "elsewhere")
	if err := os.Symlink(later, filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RC_SHARE_DIR", filepath.Join(root, "dangling")) // as a share on a disk not mounted yet
	if got := loadConfig().Share; got != later {
		t.Errorf("a share behind a link that leads nowhere yet is %q, not %q", got, later)
	}
	if dirExists(filepath.Join(root, "disk")) { // the disk does not keep the cases apart
		if got := realDir(filepath.Join(root, "disk")); got != filepath.Join(root, "Disk") {
			t.Errorf("realDir gave %q", got)
		}
	}
}

func TestARootsFileThatDoesNotParseIsKept(t *testing.T) {
	w := newV1World(t)
	const torn = `["/some/where", `
	w.write("config/roots.json", torn, 0o644)
	other := filepath.Join(w.root, "other")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if status, reason := w.s.addRootPath(other); status != "failed" || !strings.Contains(reason, "roots.json") {
		t.Error(status, reason)
	}
	if got, _ := os.ReadFile(w.s.cfg.RootsFile); string(got) != torn {
		t.Errorf("it now holds %s", got)
	}
}

func TestANewProjectShowsItsBranchAtOnce(t *testing.T) {
	w := newV1World(t)
	w.s.cfg.GitTTL = 3600
	w.s.st().git.get("fresh") // a poll that came before its repo
	wantCode(t, w.do("POST", "/projects", `{"name":"fresh"}`), 200)
	if st := w.do("GET", "/status", ""); !strings.Contains(st.body, `"branch"`) {
		t.Error(st.body)
	}
}

// printed is what fn writes to standard output, where the log goes.
func printed(t *testing.T, fn func()) string {
	t.Helper()
	was := os.Stdout
	defer func() { os.Stdout = was }()
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	os.Stdout = file
	fn()
	out, _ := os.ReadFile(file.Name())
	return string(out)
}

func TestACheckpointThatIsNotMadeIsLogged(t *testing.T) {
	was := snapWait
	defer func() { snapWait = was }()
	t.Setenv("RC_SNAPSHOT", "1")
	s := newV1World(t).s
	_ = os.MkdirAll(s.projectDir("p"), 0o755)
	s.cfg.GitBin = filepath.Join(t.TempDir(), "git")
	for script, says := range map[string]string{
		"#!/bin/sh\nexec sleep 5\n": "did not finish",
		// git says this one on its standard output
		"#!/bin/sh\n[ \"$5\" != create ] || { echo needs merge; exit 1; }\n":                                     "needs merge",
		"#!/bin/sh\n[ \"$5\" != create ] || { echo index.lock >&2; exit 1; }\n":                                  "index.lock",
		"#!/bin/sh\necho 'fatal: detected dubious ownership' >&2; exit 128\n":                                    "dubious",
		"#!/bin/sh\necho 'fatal: not a git repository (or any of the parent directories): .git' >&2; exit 128\n": "",
		"#!/bin/sh\necho 'fatal: not a git repository: /x/.git' >&2; exit 128\n":                                 "/x/.git", // a worktree whose repository is gone
		"#!/bin/sh\n[ \"$5\" != create ] || { echo 'not a git repository (or any' >&2; exit 1; }\n":              "not a git",
	} {
		snapWait = 10 * time.Second
		if says == "did not finish" {
			snapWait = 200 * time.Millisecond
		}
		told := "#!/bin/sh\n[ \"$1\" != version ] || { echo git version 2.98.0; exit; }\n"
		_ = os.WriteFile(s.cfg.GitBin, []byte(strings.Replace(script, "#!/bin/sh\n", told, 1)), 0o755)
		var ref string
		out := printed(t, func() { ref = s.snapshot("p") })
		if ref != "" || !strings.Contains(out, says) || (says == "") != (out == "") {
			t.Errorf("snapshot gave %q and logged %q, want %q", ref, out, says)
		}
	}
	// git says the same of a folder whose .git is damaged
	_ = os.WriteFile(s.cfg.GitBin, []byte("#!/bin/sh\necho 'not a git repository (or any' >&2; exit 128\n"), 0o755)
	_ = os.Mkdir(filepath.Join(s.projectDir("p"), ".git"), 0o755)
	if out := printed(t, func() { s.snapshot("p") }); !strings.Contains(out, "failed") {
		t.Errorf("a damaged repository is passed over: %q", out)
	}
}

func TestADateNoClientCanReadIsNotSent(t *testing.T) {
	for year, want := range map[int]string{2026: "2026-01-02T00:00:00Z", 10000: "1970-01-01T00:00:00Z", -1: "1970-01-01T00:00:00Z"} {
		if got := rfc3339(time.Date(year, 1, 2, 0, 0, 0, 0, time.UTC)); got != want {
			t.Errorf("year %d is sent as %s", year, got)
		}
	}
}

func TestAFailedRenameLeavesAByteToSend(t *testing.T) {
	dir := t.TempDir()
	tmp, target := filepath.Join(dir, "part"), filepath.Join(dir, "target")
	if err := os.WriteFile(tmp, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if finalizeUpload(tmp, target) == nil {
		t.Fatal("a file replaced a folder")
	}
	if held := haveBytes(tmp); held != 4 {
		t.Errorf("HEAD would report %d of 5 bytes, and a client with all 5 takes it as stored", held)
	}
	other := filepath.Join(dir, "other")
	if err := errors.Join(os.Rename(tmp, other), os.Symlink(other, tmp)); err != nil {
		t.Fatal(err)
	}
	if finalizeUpload(tmp, target) == nil {
		t.Fatal("a link replaced a folder")
	}
	if held := haveBytes(other); held != 4 {
		t.Errorf("the file behind a link that took the part's place now has %d of 4 bytes", held)
	}
}

func TestAPathTooLongForTheDiskIsRefusedFirst(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs macOS, whose paths end at 1024 bytes")
	}
	w := newWorld(t)
	folder := "deep"
	for len(w.share)+len(folder)+220 < 1020 {
		folder += "/" + strings.Repeat("d", 100)
	}
	if err := os.MkdirAll(filepath.Join(w.share, folder), 0o755); err != nil {
		t.Fatal(err)
	}
	w.upGet(folder+"/"+strings.Repeat("n", 250), 5, "k").wantProblem(t, http.StatusBadRequest)
	if r := w.upGet(folder+"/n", 5, "k"); r.code != 200 {
		t.Error(fmt.Sprint(r.code, " ", string(r.body)))
	}
}

// cannedTmux answers list-panes and capture-pane from files in the returned folder, and notes
// every call in its log.
func cannedTmux(t *testing.T, w *v1World) (dir string) {
	t.Helper()
	dir = t.TempDir()
	script := "#!/bin/sh\ncd '" + dir + `'
echo "$*" >> log
case "$1" in
has-session) exit 1;;
capture-pane) cat screen;;
list-panes) cat dead; [ -e dead.next ] && mv dead.next dead;;
esac
exit 0
`
	was := tmuxPath.bin
	t.Cleanup(func() { tmuxPath.bin = was })
	tmuxPath.bin = filepath.Join(dir, "tmux")
	put(t, tmuxPath.bin, script)
	return dir
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyADialogAtTheBottomIsAnswered(t *testing.T) {
	w := newV1World(t)
	dir := cannedTmux(t, w)
	thread := strings.Repeat("a line of the thread\n", 9)
	keys := func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "log"))
		return strings.Contains(string(b), "send-keys")
	}
	put(t, filepath.Join(dir, "screen"), "Resume from summary\n"+thread)
	if reason := w.s.settlePrompt("rc-p", "p"); reason != "" || keys() {
		t.Error("a thread that only mentions the dialog was answered:", reason)
	}
	put(t, filepath.Join(dir, "screen"), thread+"Trust it?\n1\n2\n3\n4\n5\n6\nEnter to confirm\n")
	if reason := w.s.settlePrompt("rc-p", "p"); !strings.HasSuffix(reason, "Trust it?") {
		t.Error("the question it is stuck at:", reason)
	}
	put(t, filepath.Join(dir, "screen"), thread+"Resume from summary\n1\n2\n")
	if reason := w.s.settlePrompt("rc-p", "p"); reason != "" || !keys() {
		t.Error("the dialog itself was not answered:", reason)
	}
}

func TestASessionIsDeadWhenAllItsPanesAre(t *testing.T) {
	w := newV1World(t)
	w.mkproject("p", false)
	dir := cannedTmux(t, w)
	for shown, want := range map[string]bool{"0\n": false, "1\n": true, "0\n1\n": false, "1\n1\n": true, "": true} {
		put(t, filepath.Join(dir, "dead"), shown)
		if got := w.s.paneDead("rc-p"); got != want {
			t.Errorf("panes %q: dead is %v", shown, got)
		}
	}
	// alive at the first look and dead at the second, whose pane would count as live for good
	put(t, filepath.Join(dir, "dead"), "0\n")
	put(t, filepath.Join(dir, "dead.next"), "1\n")
	put(t, filepath.Join(dir, "screen"), "boom\n")
	if reason := w.s.spawn1("rc-p", "p", []string{"claude"}, nil); reason != "boom" {
		t.Errorf("a session that died late is %q", reason)
	}
}

func TestAStateIsForgottenInAFolderOfAnyName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "st[1]")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "a.json"), `{"project": "p"}`)
	put(t, filepath.Join(dir, "b.json"), `{"project": "q"}`)
	(&Server{cfg: &Config{StateDir: dir}}).forgetStates("p")
	if left, _ := os.ReadDir(dir); len(left) != 1 || left[0].Name() != "b.json" {
		t.Error(left)
	}
}

func TestRootsAsTheyAreWrittenAndAsTheyAre(t *testing.T) {
	w := newV1World(t)
	file := w.s.cfg.RootsFile
	folder := func(name string) string {
		dir := filepath.Join(w.root, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	add := func(path, want string) {
		t.Helper()
		if status, reason := w.s.addRootPath(path); status != want {
			t.Errorf("adding %s: %s %s", path, status, reason)
		}
	}
	put(t, file, "null") // what it held is not known
	add(folder("One"), "failed")
	put(t, file, "\n")
	add(filepath.Join(w.root, "One"), "added")

	kept := filepath.Join(w.root, "kept.json") // not there yet
	if err := errors.Join(os.Remove(file), os.Symlink(kept, file)); err != nil {
		t.Fatal(err)
	}
	add(filepath.Join(w.root, "One"), "added")
	if to, _ := os.Readlink(file); to != kept || !fileExists(kept) {
		t.Error("the link was replaced:", to)
	}

	pipe := filepath.Join(w.root, "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { add(pipe, "badpath"); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("a named pipe blocks the request")
	}

	for _, name := range []string{"One", "one"} {
		if got := w.do("POST", "/projects", `{"name":"`+name+`"}`); got.code != 400 && got.code != 409 {
			t.Errorf("project %s takes the place of the root: %d", name, got.code)
		}
	}
	if !dirExists(filepath.Join(w.root, "one")) {
		return // the disk keeps the cases apart
	}
	put(t, file, `["`+filepath.Join(w.root, "oNE")+`"]`)
	if got := w.s.extraRoots(); len(got) != 1 || got[0].label != "One" {
		t.Error("a root typed in another case:", got)
	}
	folder("Two")
	add(filepath.Join(w.root, "tWO"), "added")
	var stored []string
	b, _ := os.ReadFile(file)
	if json.Unmarshal(b, &stored); filepath.Base(stored[1]) != "Two" {
		t.Error("it is stored as typed:", stored)
	}
	t.Setenv("RC_PROJECTS_PARENT", filepath.Join(w.root, "PROJECTS"))
	if got := loadConfig().Parent; got != w.s.cfg.Parent {
		t.Error("the projects folder is", got)
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestAnAnswerWithoutABodyHasADeadlineToo(t *testing.T) {
	was := stallTimeout
	stallTimeout = 300 * time.Millisecond
	ts := httptest.NewServer(&Server{cfg: &Config{Token: "t", Share: t.TempDir()}})
	t.Cleanup(func() { ts.Close(); stallTimeout = was })
	c, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// it asks and never reads, until the buffers both ways are full
	asks := []byte(strings.Repeat("HEAD /x HTTP/1.1\r\nHost: x\r\n\r\n", 1000))
	for err == nil {
		_ = c.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		_, err = c.Write(asks)
	}
	time.Sleep(5 * stallTimeout)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.Copy(io.Discard, c); errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("the connection is still served")
	}
}

func TestADeadlineOfOneAnswerDoesNotEndTheNext(t *testing.T) {
	was := stallTimeout
	stallTimeout = 200 * time.Millisecond
	share, _ := filepath.EvalSymlinks(t.TempDir())
	ts := httptest.NewServer(&Server{cfg: &Config{Token: "t", Share: share}})
	t.Cleanup(func() { ts.Close(); stallTimeout = was })
	c, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	from := bufio.NewReader(c)
	_, _ = io.WriteString(c, "GET /version HTTP/1.1\r\nHost: x\r\n\r\n")
	res, err := http.ReadResponse(from, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	time.Sleep(2 * stallTimeout)
	// net/http sends the 100 itself, past timedWriter, and clears the deadline between requests
	_, _ = io.WriteString(c, "PUT /files/a?token=t HTTP/1.1\r\nHost: x\r\nContent-Length: 1\r\nExpect: 100-continue\r\n\r\n")
	if line, err := from.ReadString('\n'); err != nil || !strings.Contains(line, "100") {
		t.Errorf("an upload on a connection that had been idle got %q, %v", line, err)
	}
}

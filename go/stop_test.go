package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// claudeNamed is a program ps shows as claude.
func claudeNamed(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink("/bin/bash", bin); err != nil {
		t.Fatal(err)
	}
	return bin
}

// claudeLike starts a process the scan takes for a claude at the desk, in dir, running script.
// gone closes when it ends. A shell is its parent, because the scan leaves out what this process
// started itself.
func claudeLike(t *testing.T, dir, script string) (pid int, gone chan struct{}) {
	t.Helper()
	// through 3, because sh gives what it runs in the background an empty stdin
	cmd := exec.Command("/bin/sh", "-c", `exec 3<&0; "$0" -c "$1" <&3 & echo $!; wait`, claudeNamed(t), script)
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fscan(out, &pid); err != nil {
		t.Fatal(err)
	}
	gone = make(chan struct{})
	go func() { _ = cmd.Wait(); close(gone) }()
	t.Cleanup(func() { _ = in.Close(); <-gone })
	return pid, gone
}

// scanned waits until the scan shows pid as a claude at the desk in dir.
func scanned(t *testing.T, pid int, dir string) claudeProc {
	t.Helper()
	for range 50 {
		for _, p := range scanClaudes() {
			if p.pid == pid && p.kind == kindDesk && p.cwd == dir {
				return p
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the scan did not find it")
	return claudeProc{}
}

func ended(gone chan struct{}) bool {
	select {
	case <-gone:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// A process id is given out again, so one that ended after the scan can be somebody else's by
// the time of the signal.
func TestAStopSparesAProcessThatTookOverTheID(t *testing.T) {
	dir := realDir(t.TempDir())
	pid, gone := claudeLike(t, dir, "read _")
	found := scanned(t, pid, dir)
	earlier := found
	earlier.started = "Thu Jan  1 00:00:00 2026"
	began := time.Now()
	if reached := killProcs([]claudeProc{earlier}); len(reached) != 0 {
		t.Error("it says it stopped", reached)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Error("it waited for the other process to end:", took)
	}
	if ended(gone) {
		t.Fatal("another process with the same id was killed")
	}
	killProcs([]claudeProc{found})
	if !ended(gone) {
		t.Fatal("the one that was meant is still running")
	}
}

func TestAStopKillsWhatIgnoresTheFirstSignal(t *testing.T) {
	t.Parallel() // it takes the 5 seconds a claude has to end by itself
	dir := realDir(t.TempDir())
	pid, gone := claudeLike(t, dir, "trap '' TERM; read _")
	killProcs([]claudeProc{scanned(t, pid, dir)})
	if !ended(gone) {
		t.Fatal("it is still running")
	}
}

// ps writes a start time in the words and the order of the locale.
func TestTheScanWorksInAnyLocale(t *testing.T) {
	t.Setenv("LC_ALL", "ja_JP.UTF-8")
	dir := realDir(t.TempDir())
	pid, gone := claudeLike(t, dir, "read _")
	killProcs([]claudeProc{scanned(t, pid, dir)})
	if !ended(gone) {
		t.Fatal("it is still running")
	}
}

// launcherLike starts what the launcher starts for proj: a tmux session with a claude in it that
// ps shows as one with remote control. Two scripts are around it, as when claude is a wrapper.
func (w *v1World) launcherLike(proj string) {
	w.t.Helper()
	w.write("wrap", "#!/bin/sh\n\"$@\"\ntrue\n", 0o755)
	wrap := filepath.Join(w.root, "wrap") + " "
	cmd := exec.Command(filepath.Join(w.root, "tmux"), "new-session", "-d", "-s", sessionName(proj),
		wrap+wrap+claudeNamed(w.t)+` -c ' --remote-control x 2>/dev/null || read _'`)
	cmd.Dir = w.s.projectDir(proj)
	if err := cmd.Run(); err != nil {
		w.t.Fatal(err)
	}
	dir := realDir(cmd.Dir)
	for range 50 {
		for _, p := range scanClaudes() {
			if p.kind == kindRemote && p.cwd == dir {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	w.t.Fatal("the scan does not see it")
}

func TestAnExternalStopSparesTheLaunchersOwn(t *testing.T) {
	w := newV1World(t)
	w.mkproject("alpha", false)
	w.launcherLike("alpha")
	r := w.do("POST", "/stop", `{"project":"alpha","kind":"external"}`)
	if r.m["changed"] != false || !w.s.hasSession("rc-alpha") {
		t.Error("it was closed:", r.body)
	}
}

// The folder of one project can be a link to another's.
func TestAnExternalStopSparesTheLaunchersOwnUnderAnotherName(t *testing.T) {
	w, more := rootsWorld(t, "a/foo")
	if err := os.Symlink(more+"/a/foo", filepath.Join(w.root, "projects", "foo")); err != nil {
		t.Fatal(err)
	}
	wantCode(t, w.do("POST", "/roots", `{"path":"`+more+`/a"}`), 204)
	w.launcherLike("foo")
	stop := func() {
		t.Helper()
		wantCode(t, w.do("POST", "/stop", `{"project":"a/foo","kind":"external"}`), 409)
		if !w.s.hasSession("rc-foo") {
			t.Fatal("it was closed")
		}
	}
	stop()
	if err := os.Remove(filepath.Join(w.root, "projects", "foo")); err != nil { // it runs on in its folder
		t.Fatal(err)
	}
	stop()
}

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// claudeLike starts a process the scan takes for a claude at the desk, in dir. gone closes when
// it ends. A shell is its parent, because the scan leaves out what this process started itself.
func claudeLike(t *testing.T, dir string) (pid int, gone chan struct{}) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	if err := os.Symlink("/bin/bash", bin); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `"$0" -c "read _" <&0 & echo $!; wait`, bin)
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

// A process id is given out again, so one that ended after the scan can be somebody else's by
// the time of the signal.
func TestAStopSparesAProcessThatTookOverTheID(t *testing.T) {
	dir := realDir(t.TempDir())
	pid, gone := claudeLike(t, dir)
	var found claudeProc
	for range 50 {
		for _, p := range scanClaudes() {
			if p.pid == pid {
				found = p
			}
		}
		if found.kind == kindDesk && found.cwd == dir {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if found.pid == 0 || found.started == "" {
		t.Fatalf("the scan did not find it with its start time: %+v", found)
	}
	earlier := found
	earlier.started = "Thu Jan  1 00:00:00 2026"
	killProcs([]claudeProc{earlier})
	select {
	case <-gone:
		t.Fatal("another process with the same id was killed")
	default:
	}
	killProcs([]claudeProc{found})
	select {
	case <-gone:
	case <-time.After(time.Second):
		t.Fatal("the one that was meant is still running")
	}
}

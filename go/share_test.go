package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestShareConfinementAndSweep(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	share := filepath.Join(root, "share")
	outside := filepath.Join(root, "outside")
	for _, d := range []string{share, outside, filepath.Join(share, "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(share, "out")); err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: &Config{Share: share}}
	for rel, want := range map[string]string{
		"/sub/../a.txt": share + "/a.txt",
		"/out/x":        "",
		"/../outside":   "",
		"/a\x00":        "",
		"/sub/":         share + "/sub",
	} {
		if got := s.shareTarget(rel); got != want {
			t.Errorf("shareTarget(%q) = %q, want %q", rel, got, want)
		}
	}
	old := filepath.Join(share, "x.RCPART")
	if err := os.WriteFile(old, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * rcpartTTL)
	_ = os.Chtimes(old, past, past)
	if n := sweepRcparts(share); n != 1 {
		t.Errorf("swept %d, want 1", n)
	}
}

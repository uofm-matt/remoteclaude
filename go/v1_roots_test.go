package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rootsWorld is a sealed world whose folder `more` is a root parent, with dirs in it.
func rootsWorld(t *testing.T, dirs ...string) (w *v1World, more string) {
	t.Helper()
	w = newV1World(t)
	more = filepath.Join(w.root, "more")
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(more, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.s.cfg.RootParents = []string{more}
	return w, more
}

func (w *v1World) removeRoot(path string) v1Reply {
	return w.do("DELETE", "/roots?path="+url.QueryEscape(path), "")
}

func (w *v1World) rename(from, to string) {
	w.t.Helper()
	if err := os.Rename(from, to); err != nil {
		w.t.Fatal(err)
	}
}

func TestARootIsRemovedWhileItsFolderIsAway(t *testing.T) {
	w, more := rootsWorld(t, "a/one")
	wantCode(t, w.do("POST", "/roots", `{"path":"`+more+`/a"}`), 204)
	w.rename(more+"/a", w.root+"/unplugged")
	wantCode(t, w.removeRoot(more+"/a"), 204)
	w.rename(w.root+"/unplugged", more+"/a")
	if now := w.s.v1RootsView(); len(now.Roots) != 0 {
		t.Error("it is a root again:", now.Roots)
	}
}

func TestARootIsRemovedWhileItsLinkedParentIsAway(t *testing.T) {
	w, more := rootsWorld(t, "a/one")
	link := w.root + "/link"
	if err := os.Symlink(more, link); err != nil {
		t.Fatal(err)
	}
	w.s.cfg.RootParents = []string{link}
	wantCode(t, w.do("POST", "/roots", `{"path":"`+more+`/a"}`), 204)
	w.rename(more, w.root+"/unplugged")
	wantCode(t, w.removeRoot(more+"/a"), 204)
	w.rename(w.root+"/unplugged", more)
	if now := w.s.v1RootsView(); len(now.Roots) != 0 {
		t.Error("it is a root again:", now.Roots)
	}
}

func TestARootWrittenByHandWithASpaceIsRemoved(t *testing.T) {
	w, more := rootsWorld(t, "a/one")
	w.write("config/roots.json", `["`+more+`/a "]`, 0o644)
	wantCode(t, w.removeRoot(more+"/a"), 204)
	if now := w.s.v1RootsView(); len(now.Roots) != 0 {
		t.Error("it is still a root:", now.Roots)
	}
}

func TestARootNamedInTheSettingIsNotRemoved(t *testing.T) {
	w, more := rootsWorld(t, "a/one")
	t.Setenv("RC_PROJECT_ROOTS", more+"/a")
	w.write("config/roots.json", `["`+more+`/a"]`, 0o644)
	if now := w.s.v1RootsView(); len(now.Roots) != 1 || now.Roots[0].Removable {
		t.Error("it is shown as removable, or not at all:", now.Roots)
	}
	wantCode(t, w.removeRoot(more+"/a"), 409)
	if err := os.Symlink(more, w.root+"/link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RC_PROJECT_ROOTS", w.root+"/link/a")
	w.rename(more+"/a", w.root+"/unplugged")
	wantCode(t, w.removeRoot(more+"/a"), 409)
}

// The two would have one name, and the first to be listed wins it.
func TestAFolderNamedLikeARootThatIsAwayIsNotOffered(t *testing.T) {
	w, _ := rootsWorld(t, "work/x")
	w.write("config/roots.json", `["`+w.root+`/disk/Work"]`, 0o644)
	if now := w.s.v1RootsView(); len(now.Offered) != 0 {
		t.Error("offered:", now.Offered)
	}
}

func TestAParentThatWasAwayAtTheStartIsOfferedFrom(t *testing.T) {
	w, _ := rootsWorld(t, "a")
	t.Setenv("RC_ROOT_PARENTS", w.root+"/disk/link")
	w.s.cfg.RootParents = loadConfig().RootParents
	if err := os.Mkdir(w.root+"/disk", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(w.root+"/more", w.root+"/disk/link"); err != nil {
		t.Fatal(err)
	}
	if now := w.s.v1RootsView(); len(now.Offered) != 1 {
		t.Error("offered:", now.Offered)
	}
}

func TestDroppingWhatIsNotListedLeavesAFileThatStillReads(t *testing.T) {
	w, more := rootsWorld(t, "a/one")
	if err := w.s.dropRoot(more + "/a"); err != nil {
		t.Fatal(err)
	}
	if status, reason := w.s.addRootPath(more + "/a"); status != "added" {
		t.Error(status, reason)
	}
}

func TestAPathToRemoveHasTheContractsLength(t *testing.T) {
	w, _ := rootsWorld(t)
	wantCode(t, w.removeRoot("/"+strings.Repeat("x", 4096)), 400)
}

func TestAddingARootAgainSaysItExistsEvenWithOneInsideIt(t *testing.T) {
	w, more := rootsWorld(t, "a/b/c")
	w.write("config/roots.json", `["`+more+`/a", "`+more+`/a/b"]`, 0o644)
	if status, reason := w.s.addRootPath(more + "/a"); status != "exists" {
		t.Error(status, reason)
	}
}

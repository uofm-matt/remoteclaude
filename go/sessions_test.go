package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureTrustedKeepsOrderAndOtherEntries(t *testing.T) {
	home := t.TempDir()
	s := &Server{cfg: &Config{Home: home, Parent: filepath.Join(home, "p")}}
	file := filepath.Join(home, ".claude.json")
	before := `{"zeta": 12345678901234567890, "projects": {"/other": {"hasTrustDialogAccepted": true}}, "alpha": [1, 2]}`
	if err := os.WriteFile(file, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	s.ensureTrusted("proj")
	got, _ := os.ReadFile(file)
	text := string(got)
	for _, want := range []string{`"hasTrustDialogAccepted": true`, `12345678901234567890`, `"allowedTools": []`, filepath.Join(home, "p", "proj")} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	if strings.Index(text, `"zeta"`) > strings.Index(text, `"projects"`) || strings.Index(text, `"projects"`) > strings.Index(text, `"alpha"`) {
		t.Errorf("key order changed:\n%s", text)
	}
	s.ensureTrusted("proj") // already trusted: the file is left alone
	again, _ := os.ReadFile(file)
	if string(again) != text {
		t.Errorf("second call rewrote the file")
	}
}

func TestFillPageDoesNotRescan(t *testing.T) {
	got := string(fillPage("a __X__ b __XY__", map[string]string{"__X__": "__XY__", "__XY__": "z"}))
	if got != "a __XY__ b z" {
		t.Errorf("got %q", got)
	}
}

func TestSplitWSKeepsTail(t *testing.T) {
	got := splitWS("  12  34   /path with  spaces/claude", 3)
	if len(got) != 3 || got[2] != "/path with  spaces/claude" {
		t.Errorf("got %q", got)
	}
}

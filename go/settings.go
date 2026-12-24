package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
)

// modelAliases are the names a /launch?model= request may pick. The bare family names go to
// the newest model of that family by exact ID; the numbered ones keep the previous models. Only these values ever reach the claude argv.
var modelAliases = map[string]string{
	"sonnet":   "claude-sonnet-5-6",
	"opus":     "claude-opus-5-6",
	"haiku":    "claude-haiku-5-5",
	"fable":    "claude-fable-5-2",
	"sonnet55": "claude-sonnet-5-5",
	"sonnet5":  "claude-sonnet-5",
	"opus55":   "claude-opus-5-5",
	"opus5":    "claude-opus-5",
	"haiku45":  "claude-haiku-4-5-20251001",
	"fable51":  "claude-fable-5-1",
}

// model is the pin every launch uses when it names none: RC_MODEL, even if empty, else the
// built-in default.
func (s *Server) model() string {
	if v, ok := os.LookupEnv("RC_MODEL"); ok {
		return v
	}
	return "claude-sonnet-5-6"
}

// resolveModel maps a ?model= value to the allowlisted value for --model. Empty is the pin.
func (s *Server) resolveModel(v string) (string, bool) {
	if v == "" {
		return s.model(), true
	}
	for _, full := range modelAliases {
		if v == full {
			return v, true
		}
	}
	m, ok := modelAliases[v]
	return m, ok
}

// pyRepr quotes a string the way Python's repr does for the common cases.
func pyRepr(v string) string {
	q := "'"
	if strings.Contains(v, "'") && !strings.Contains(v, `"`) {
		q = `"`
	}
	var b strings.Builder
	b.WriteString(q)
	for _, r := range v {
		switch {
		case r == '\\':
			b.WriteString(`\\`)
		case string(r) == q:
			b.WriteString(`\` + q)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString(q)
	return b.String()
}

func unknownModelReason(v string) string {
	var aliases, full []string
	for a, m := range modelAliases {
		aliases = append(aliases, a)
		if _, isAlias := modelAliases[m]; !isAlias {
			full = append(full, m)
		}
	}
	sort.Strings(aliases)
	sort.Strings(full)
	return fmt.Sprintf("unknown model %s; allowed: %s, or the full IDs %s",
		pyRepr(v), strings.Join(aliases, " "), strings.Join(full, " "))
}

// toggles reads the persisted switches, keeping real bools only. A missing, unreadable or
// torn file reads as empty, so nothing on disk can break a launch or flip a switch.
func (s *Server) toggles() map[string]bool {
	out := map[string]bool{}
	b, err := os.ReadFile(s.cfg.SettingsFile)
	if err != nil {
		return out
	}
	var data map[string]any
	if json.Unmarshal(b, &data) != nil {
		return out
	}
	for k, v := range data {
		if on, ok := v.(bool); ok {
			out[k] = on
		}
	}
	return out
}

func (s *Server) toggled(key, on, off, def string) string {
	t := s.toggles()
	if v, ok := t[key]; ok {
		if v {
			return on
		}
		return off
	}
	return def
}

// resume is "fork" (branch the thread on resume), "continue" or "off".
func (s *Server) resume() string {
	return s.toggled("fork", "fork", "continue", env("RC_RESUME", "continue"))
}

// spawn is "worktree" (each session in its own tree) or the same-dir default.
func (s *Server) spawn() string {
	return s.toggled("worktree", "worktree", "same-dir", env("RC_SPAWN", "same-dir"))
}

var settingsMu sync.Mutex

// setToggle persists one switch (fork or worktree) atomically.
func (s *Server) setToggle(name string, on bool) (string, string) {
	if name != "fork" && name != "worktree" {
		return "badname", "unknown setting " + pyRepr(name)
	}
	settingsMu.Lock()
	defer settingsMu.Unlock()
	t := s.toggles()
	t[name] = on
	b, _ := json.Marshal(t)
	if err := writeAtomic(s.cfg.SettingsFile, "settings.", b); err != nil {
		return "failed", err.Error()
	}
	return "set", ""
}

// settings is GET /settings?name=fork|worktree&on=1.
func (s *Server) settings(w http.ResponseWriter, r *http.Request, q url.Values) {
	name := q.Get("name")
	status, reason := s.setToggle(name, q.Get("on") == "1")
	logEvent("settings", dashIfEmpty(name), status)
	payload := map[string]any{"status": status}
	if reason != "" {
		payload["reason"] = reason
	}
	s.jsonOut(w, 200, payload)
}

func dashIfEmpty(v string) string {
	if v == "" {
		return "-"
	}
	return v
}

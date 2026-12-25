package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config mirrors rc_config.py: every value comes from the same RC_* environment variables
// with the same defaults, so the Go server is a drop-in for the Python one.
type Config struct {
	Parent       string // RC_PROJECTS_PARENT, realpath'd
	Share        string // RC_SHARE_DIR, realpath'd
	StateDir     string // RC_STATE_DIR
	TokenFile    string
	RootsFile    string
	SettingsFile string
	Token        string
	Port         int
	TLSPort      int    // RC_TLS_PORT
	TLSDir       string // RC_TLS_DIR
	Bind         string
	StopWait     float64 // seconds
	GitTTL       float64
	DeskTTL      float64
	GitBin       string
	TmuxBin      string
	ClaudeBin    string
	Model        string // RC_MODEL pin
	Groups       map[string]bool
	ExtraRoots   []string // RC_PROJECT_ROOTS
	Home         string
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return def
}

func expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[1:])
	}
	return p
}

func realpath(p string) string {
	p = expand(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func envFloat(key string, def float64) float64 {
	if v, err := strconv.ParseFloat(os.Getenv(key), 64); err == nil {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return v
	}
	return def
}

func loadConfig() *Config {
	home, _ := os.UserHomeDir()
	c := &Config{
		Parent:       realpath(env("RC_PROJECTS_PARENT", "~/projects")),
		Share:        realpath(env("RC_SHARE_DIR", "~/rc-share")),
		TokenFile:    expand(env("RC_LAUNCHER_TOKEN_FILE", "~/.config/rc-launcher/token")),
		RootsFile:    expand(env("RC_LAUNCHER_ROOTS_FILE", "~/.config/rc-launcher/roots.json")),
		SettingsFile: expand(env("RC_LAUNCHER_SETTINGS_FILE", "~/.config/rc-launcher/settings.json")),
		StateDir:     expand(env("RC_STATE_DIR", filepath.Join(home, ".cache", "rc-state"))),
		Bind:         env("RC_LAUNCHER_BIND", "0.0.0.0"),
		StopWait:     envFloat("RC_STOP_WAIT", 5),
		GitTTL:       envFloat("RC_GIT_TTL", 30),
		DeskTTL:      envFloat("RC_DESK_TTL", 10),
		GitBin:       env("RC_GIT_BIN", "git"),
		TmuxBin:      env("RC_TMUX_BIN", "tmux"),
		ClaudeBin:    expand(env("RC_CLAUDE_BIN", "~/.local/bin/claude")),
		Model:        os.Getenv("RC_MODEL"),
		Groups:       map[string]bool{},
		Home:         home,
	}
	c.Port = envInt("RC_LAUNCHER_PORT", 8787)
	c.TLSPort = envInt("RC_TLS_PORT", 8788)
	c.TLSDir = expand(env("RC_TLS_DIR", filepath.Join(filepath.Dir(c.TokenFile), "tls")))
	for _, g := range strings.Split(os.Getenv("RC_PROJECT_GROUPS"), ",") {
		if g = strings.TrimSpace(g); g != "" {
			c.Groups[g] = true
		}
	}
	if b, err := os.ReadFile(c.TokenFile); err == nil {
		c.Token = strings.TrimSpace(string(b))
	}
	return c
}

package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestGoogleSet(t *testing.T) {
	w := newV1World(t)
	const web, app = "1-w.apps.googleusercontent.com", "1-a.apps.googleusercontent.com"
	good := map[string]string{"web": web, "android": app, "email": "Owner@Gmail.com",
		"home": "10.1.2.3/24,192.168.7.0/24", "not-home": "10.1.2.1,10.1.2.250"}
	run := func(change map[string]string, more ...string) int {
		args := []string{"set"}
		for k, v := range good {
			if c, ok := change[k]; ok {
				v = c
			}
			args = append(args, "--"+k, v)
		}
		return googleCommand(w.s.cfg, append(args, more...))
	}
	for name, change := range map[string]map[string]string{
		"no web client":            {"web": ""},
		"a secret for a client id": {"web": "GOCSPX-abc"},
		"one client twice":         {"android": web},
		"a work address":           {"email": "owner@example.com"},
		"no address":               {"email": "@gmail.com"},
		"no home":                  {"home": ""},
		"everywhere":               {"home": "0.0.0.0/0"},
		"half of a private net":    {"home": "10.0.0.0/9"},
		"a public range":           {"home": "8.8.8.0/24"},
		"the tailnet":              {"home": "100.64.0.0/16"},
		"IPv6":                     {"home": "fd00::/64"},
		"a range as an address":    {"not-home": "10.1.2.0/24"},
	} {
		if run(change) != 2 {
			t.Error("taken:", name)
		}
	}
	if run(nil, "extra") != 2 || run(nil, "--hoem", "x") != 2 || googleCommand(w.s.cfg, nil) != 2 {
		t.Error("an argument it does not know was let through")
	}
	if _, err := os.Stat(w.s.cfg.googleFile()); !os.IsNotExist(err) {
		t.Fatal("a refused command wrote the file")
	}
	if run(nil) != 0 {
		t.Fatal("refused a good one")
	}
	if st, err := os.Stat(w.s.cfg.googleFile()); err != nil || st.Mode().Perm() != 0o600 {
		t.Error("file mode:", st.Mode(), err)
	}
	g, on := w.s.google()
	if !on || g.Web != web || g.Android != app {
		t.Fatal("not read back:", g, on)
	}
	for remote, home := range map[string]bool{"10.1.2.99:5": true, "[::ffff:10.1.2.99]:5": true, "192.168.7.4:5": true, "127.0.0.1:5": false,
		"10.1.2.1:5": false, "[::ffff:10.1.2.1]:5": false, "10.1.2.250:5": false, "10.1.3.1:5": false, "[fd00::1]:5": false, "": false} {
		if g.atHome(remote) != home {
			t.Error(remote, "at home:", !home)
		}
	}
}

func TestStatusSaysWhenTheTokenEnds(t *testing.T) {
	w := newV1World(t)
	f, _ := readDevices(w.s.cfg.deviceFile())
	_, body := w.as(v1TestToken, "GET", "/status", nil)
	if want := `"token_expires_at":"` + f.Devices[0].end().UTC().Format(time.RFC3339) + `"`; !strings.Contains(body, want) {
		t.Error("no", want, "in", body)
	}
}

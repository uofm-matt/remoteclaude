package main

import (
	_ "embed"
	"encoding/json"
	"html"
	"net/http"
	"os"
	"sort"
	"strings"
)

// launcherPage is PRODUCED by gen_page_asset.py from rc_page.py; it keeps the per-request
// __PLACEHOLDER__s that renderPage fills.
//
//go:embed assets/launcher_page.html
var launcherPage string

// jsValue is JSON for splicing into a <script> body. Go's encoder already escapes < > and &,
// so a value holding "</script>" cannot break out.
func jsValue(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// fillPage fills every placeholder in one pass, so injected data (a project dir named
// __LOGIN__, which the name rule permits) is never rescanned and rewritten.
func fillPage(template string, values map[string]string) []byte {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	// longest first: the replacer takes the first key that matches at a position
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	pairs := make([]string, 0, 2*len(keys))
	for _, k := range keys {
		pairs = append(pairs, k, values[k])
	}
	return []byte(strings.NewReplacer(pairs...).Replace(template))
}

func hostName() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	return h
}

// renderPage is the status view rendered as the launcher page.
func (s *Server) renderPage() []byte {
	live := s.statusPayload()
	return fillPage(launcherPage, map[string]string{
		"__PROJECTS__":  jsValue(live.Projects),
		"__RUNNING__":   jsValue(live.Running),
		"__STATES__":    jsValue(live.States),
		"__GITSTATES__": jsValue(live.Git),
		"__DESK__":      jsValue(live.Desk),
		"__EXT__":       jsValue(live.Extrc),
		"__LOGIN__":     jsValue(live.Login),
		"__SETTINGS__":  jsValue(live.Settings),
		"__MODEL__":     html.EscapeString(live.Model),
		"__HOST__":      html.EscapeString(hostName()),
	})
}

// page is GET /: the launcher page, which sets the cookie the page's own requests use.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	s.send(w, r, 200, s.renderPage(), sendOpts{setCookie: true})
}

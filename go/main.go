// Command rcgo is a Go implementation of the remoteclaude launcher's HTTP surface, held to
// the same contract tests as rc_launcher.py (api/current.yaml, tests/contract). Run it with
// the launcher's RC_* environment.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Server holds the shared state every route needs. Route code lives in share.go (files and
// uploads), sessions.go (launch, stop, create, roots), settings.go and status.go (the page,
// /status, /version); this file owns auth, routing and the response helpers.
type Server struct {
	cfg *Config
}

func main() {
	cfg := loadConfig()
	if len(os.Args) > 1 && os.Args[1] == "token" {
		os.Exit(tokenCommand(cfg, os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "cert" {
		os.Exit(certCommand(cfg, os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "google" {
		os.Exit(googleCommand(cfg, os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "login" {
		os.Exit(loginCommand(cfg, os.Args[2:]))
	}
	if cfg.Token == "" {
		log.Fatal("no launcher token: run install.sh (writes ~/.config/rc-launcher/token)")
	}
	if u := os.Getenv("RC_GOOGLE_KEYS_URL"); u != "" {
		if err := pairing.keys.takeKeysFrom(u); err != nil {
			log.Fatal("RC_GOOGLE_KEYS_URL: ", err)
		}
	}
	s := &Server{cfg: cfg}
	s.version() // now, because an install may replace the file while this build goes on running
	go sweepLoop(cfg.Share)
	srv := &http.Server{
		Handler: s,
		// a client that never finishes its headers, or sits idle, is dropped after a minute
		ReadHeaderTimeout: 60 * time.Second,
		IdleTimeout:       60 * time.Second, // a kept connection is reaped after a minute
		TLSConfig:         cfg.tlsConfig(),
		Protocols:         new(http.Protocols),
	}
	srv.Protocols.SetHTTP1(true) // no HTTP/2: the contract suite only speaks HTTP/1.1
	// Having no certificate is a choice. One that cannot be used, or a taken port, stops the
	// server here, because running on without HTTPS would look like a network fault to clients.
	switch _, err := cfg.loadServerCert(); {
	case errors.Is(err, os.ErrNotExist):
		fmt.Println("no HTTPS and no v1 API: make a certificate with `rcgo cert HOST`")
	case err != nil:
		log.Fatal(cfg.serverCert(), ": ", err)
	default:
		ln := listen(cfg.TLSBind, cfg.TLSPort)
		fmt.Printf("rcgo on https://%s\n", ln.Addr())
		go func() { log.Fatal(srv.ServeTLS(ln, "", "")) }()
	}
	ln := listen(cfg.Bind, cfg.Port)
	fmt.Printf("rcgo on http://%s parent=%s\n", ln.Addr(), cfg.Parent)
	log.Fatal(srv.Serve(ln))
}

func listen(host string, port int) net.Listener {
	ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		log.Fatal(err)
	}
	return ln
}

// stallTimeout is how long a client may take to send or to accept the next piece. Without it
// one that stops, with a token or not, holds its connection for good.
var stallTimeout = time.Minute // a variable for the tests

// timedWriter gives each write its own stallTimeout, so a long download is fine as long as it
// moves.
type timedWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func (t timedWriter) Write(b []byte) (int, error) {
	_ = t.rc.SetWriteDeadline(time.Now().Add(stallTimeout))
	return t.ResponseWriter.Write(b)
}

// WriteHeader too, for an answer without a body: net/http sends it after the handler is done.
func (t timedWriter) WriteHeader(code int) {
	_ = t.rc.SetWriteDeadline(time.Now().Add(stallTimeout))
	t.ResponseWriter.WriteHeader(code)
}

// Unwrap is how a ResponseController finds the connection.
func (t timedWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

// ServeHTTP is the whole router. /version is the only unauthenticated route; everything
// else is checked for the token before it is routed, so an unknown path is 403 without it.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	if r.ContentLength != 0 { // a body that stops arriving; the uploads extend this as they read
		_ = rc.SetReadDeadline(time.Now().Add(stallTimeout))
	}
	w = timedWriter{w, rc}
	q := r.URL.Query()
	if r.Method == http.MethodGet && r.URL.Path == "/version" {
		s.jsonOut(w, 200, map[string]string{"version": s.version()})
		return
	}
	if isV1(r.URL.Path) {
		s.serveV1(w, r)
		return
	}
	if r.TLS != nil { // the port the network can reach has v1 and nothing that takes the shared token
		s.send(w, r, http.StatusNotFound, []byte("not found"), sendOpts{closeConn: r.ContentLength != 0})
		return
	}
	if !s.authed(r, q) || actions[r.URL.Path] && !ownOrigin(r) {
		s.send(w, r, 403, []byte("forbidden"), sendOpts{closeConn: r.Method == http.MethodPut})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.routeGet(w, r, q)
	case http.MethodPut:
		s.routePut(w, r, q)
	case http.MethodDelete:
		s.routeDelete(w, r, q)
	case http.MethodHead:
		s.routeHead(w, r, q)
	default:
		s.send(w, r, 501, []byte("unsupported"), sendOpts{closeConn: true})
	}
}

// the routes that change something, all reached by GET
var actions = map[string]bool{"/launch": true, "/stop": true, "/create": true, "/addroot": true, "/settings": true}

// ownOrigin is false when a browser says that a page of another origin asked. SameSite=Strict
// lets one on another port of the same host send the cookie. A client that sends neither header
// (curl) has no cookie of the user's to misuse.
func ownOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" {
		return site == "same-origin" || site == "none"
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host == r.Host
}

func isFiles(path string) bool { return path == "/files" || strings.HasPrefix(path, "/files/") }

func (s *Server) routeGet(w http.ResponseWriter, r *http.Request, q url.Values) {
	switch p := r.URL.Path; p {
	case "/":
		s.page(w, r)
	case "/status":
		s.status(w, r)
	case "/create":
		s.create(w, r, q)
	case "/addroot":
		s.addRoot(w, r, q)
	case "/settings":
		s.settings(w, r, q)
	case "/launch", "/stop":
		s.sessionVerb(w, r, q)
	default:
		if isFiles(p) {
			s.files(w, r)
			return
		}
		s.send(w, r, 404, []byte("not found"), sendOpts{})
	}
}

func (s *Server) routePut(w http.ResponseWriter, r *http.Request, q url.Values) {
	if isFiles(r.URL.Path) {
		s.upload(w, r)
		return
	}
	s.send(w, r, 404, []byte("not found"), sendOpts{closeConn: true})
}

func (s *Server) routeDelete(w http.ResponseWriter, r *http.Request, q url.Values) {
	if isFiles(r.URL.Path) {
		s.deleteFile(w, r)
		return
	}
	s.send(w, r, 404, []byte("not found"), sendOpts{})
}

func (s *Server) routeHead(w http.ResponseWriter, r *http.Request, q url.Values) {
	s.headUpload(w, r)
}

// authed: the token in ?token= or in an rc_token cookie, compared in constant time.
func (s *Server) authed(r *http.Request, q url.Values) bool {
	if s.cfg.Token == "" {
		return false
	}
	want := []byte(s.cfg.Token)
	if subtle.ConstantTimeCompare([]byte(q.Get("token")), want) == 1 {
		return true
	}
	// Only the first Cookie header line is read, like the Python server.
	line := r.Header.Get("Cookie")
	for _, part := range strings.Split(line, ";") {
		k, v, _ := strings.Cut(part, "=")
		if strings.TrimSpace(k) == "rc_token" && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(v)), want) == 1 {
			return true
		}
	}
	return false
}

type sendOpts struct {
	ctype     string // default text/html; charset=utf-8
	setCookie bool   // the rc_token cookie, on / and folder pages only
	closeConn bool   // a bail-out that did not read the request body
}

// send writes one launcher-made answer: Content-Length, no-store, no-referrer, and the
// optional cookie. A HEAD reply carries headers only (net/http drops the body itself).
func (s *Server) send(w http.ResponseWriter, r *http.Request, code int, body []byte, o sendOpts) {
	if code >= 400 {
		logEvent("http", r.Method+" "+r.URL.Path, strconv.Itoa(code))
	}
	h := w.Header()
	if o.ctype == "" {
		o.ctype = "text/html; charset=utf-8"
	}
	h.Set("Content-Type", o.ctype)
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	if o.setCookie {
		h.Set("Set-Cookie", "rc_token="+s.cfg.Token+"; HttpOnly; SameSite=Strict; Path=/; Max-Age=31536000")
	}
	if o.closeConn {
		h.Set("Connection", "close")
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func (s *Server) jsonOut(w http.ResponseWriter, code int, v any) {
	b, _ := json.Marshal(v)
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

// jsonError is the refusal the app parses: {"error": msg} plus any extra members, compact.
func (s *Server) jsonError(w http.ResponseWriter, r *http.Request, code int, msg string, closeConn bool, extra map[string]any) {
	m := map[string]any{"error": msg}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	s.send(w, r, code, b, sendOpts{ctype: "application/json", closeConn: closeConn})
}

// logEvent writes one audit line, "<MT time>  <action> <proj> -> <result>", to stdout,
// with control characters in proj and result escaped so no caller can forge a line.
func logEvent(action, proj, result string) {
	esc := func(s string) string {
		var b strings.Builder
		for _, c := range s {
			if c < 0x20 || (c >= 0x7f && c <= 0x9f) {
				fmt.Fprintf(&b, "\\x%02x", c)
			} else {
				b.WriteRune(c)
			}
		}
		return b.String()
	}
	loc, err := time.LoadLocation("America/Denver")
	if err != nil {
		loc = time.UTC
	}
	fmt.Fprintf(os.Stdout, "%s MT  %-6s %s -> %s\n", time.Now().In(loc).Format("2006-01-02 15:04:05"), action, esc(proj), esc(result))
}

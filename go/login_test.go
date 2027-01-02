package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const deskSecret = "a-secret-from-google"

// loginWorld is a server with real certificates on a port of its own, a Google that answers the
// browser and the exchange, and a person who signs in as the owner. Home is somewhere else, so
// only the rule for this computer lets it in.
type loginWorld struct {
	*v1World
	login
	google   google
	claims   map[string]any // changes to what Google signs
	asked    url.Values     // what the browser was opened with
	lose     int            // so many sign-ins are taken by the server and never answered
	admitted func()         // runs when the server has taken one
}

func newLoginWorld(t *testing.T) *loginWorld {
	w := &loginWorld{v1World: newV1World(t), google: fakeGoogle(t), admitted: func() {}}
	g, cfg := w.google, w.s.cfg
	cfg.TLSDir = filepath.Join(w.root, "config", "tls")
	if _, _, err := makeCerts(cfg.TLSDir, []string{"10.0.0.5", "box.local"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.TLSPort = ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{TLSConfig: cfg.tlsConfig(), Handler: http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			w.s.ServeHTTP(rw, r)
			return
		}
		if w.lose > 0 {
			w.lose--
			w.s.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		w.s.ServeHTTP(rw, r)
		w.admitted()
	})}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	exchange := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		sum := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
		a := map[string]any{"error": "invalid_grant", "error_description": "not as asked"}
		if r.PostFormValue("code") == "the-code" && r.PostFormValue("grant_type") == "authorization_code" &&
			r.PostFormValue("client_id") == "desk" && r.PostFormValue("client_secret") == deskSecret &&
			r.PostFormValue("redirect_uri") == w.asked.Get("redirect_uri") && b64(sum[:]) == w.asked.Get("code_challenge") {
			c := map[string]any{"aud": "desk", "azp": "desk", "nonce": w.asked.Get("nonce")}
			for k, v := range w.claims {
				c[k] = v
			}
			a = map[string]any{"id_token": g.sign(c), "refresh_token": "not-to-be-kept", "access_token": "nor-this"}
		} else {
			rw.WriteHeader(400)
		}
		_ = json.NewEncoder(rw).Encode(a)
	}))
	t.Cleanup(func() { srv.Close(); exchange.Close() })
	w.login = login{cfg, "https://accounts.example/auth", exchange.URL, nil, 5 * time.Second}
	w.open = func(address string) error {
		w.browser(address)
		return w.back("/", url.Values{"code": {"the-code"}, "state": {w.asked.Get("state")}}, 200)
	}
	w.settings(googleFile{Web: "web", Android: "app", Email: "owner@gmail.com", Desktop: "desk", DesktopSecret: deskSecret,
		Home: []netip.Prefix{netip.MustParsePrefix("10.9.9.0/24")}})
	return w
}

func (w *loginWorld) settings(g googleFile) {
	b, _ := json.Marshal(g)
	w.write("config/google.json", string(b), 0o600)
}

func (w *loginWorld) browser(address string) {
	u, err := url.Parse(address)
	if err != nil {
		w.t.Fatal(err)
	}
	w.asked = u.Query()
}

// back is the browser coming back from Google.
func (w *loginWorld) back(path string, q url.Values, want int) error {
	resp, err := http.Get(w.asked.Get("redirect_uri") + path + "?" + q.Encode())
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != want {
		w.t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
	}
	return nil
}

func (w *loginWorld) kept() string {
	b, _ := os.ReadFile(w.cfg.loginFile())
	return strings.TrimSpace(string(b))
}

// live is how many tokens work, the one every world starts with included.
func (w *loginWorld) live() (n int) {
	f, err := readDevices(w.cfg.deviceFile())
	if err != nil {
		w.t.Fatal(err)
	}
	for _, d := range f.Devices {
		if d.SHA256 != "" {
			n++
		}
	}
	return n
}

func TestLoginSignsThisComputerIn(t *testing.T) {
	w := newLoginWorld(t)
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	first := w.kept()
	if st, err := os.Stat(w.cfg.loginFile()); err != nil || st.Mode().Perm() != 0o600 {
		t.Error("the file with the token:", st, err)
	}
	if !newToken.MatchString(first) || w.st(first) != 200 {
		t.Fatal("the token does not work")
	}
	for k, want := range map[string]string{"client_id": "desk", "response_type": "code", "scope": "openid email",
		"prompt": "select_account", "code_challenge_method": "S256"} {
		if w.asked.Get(k) != want {
			t.Errorf("Google was asked with %s=%q", k, w.asked.Get(k))
		}
	}
	if host, _, _ := net.SplitHostPort(strings.TrimPrefix(w.asked.Get("redirect_uri"), "http://")); host != "127.0.0.1" {
		t.Error("the answer comes back to", host)
	}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if next := w.kept(); next == first || w.st(next) != 200 || w.st(first) != 401 || w.live() != 2 {
		t.Error("signing in again leaves", w.live()-1, "tokens for this computer, want only the new one")
	}
	w.revoke(w.kept())
	if err := w.run(); err != nil || w.st(w.kept()) != 200 {
		t.Error("after a revoke:", err)
	}
}

func TestOnlyGooglesAnswerCounts(t *testing.T) {
	w := newLoginWorld(t)
	w.open = func(address string) error {
		w.browser(address)
		state := w.asked.Get("state")
		return errors.Join(
			w.back("/", url.Values{"code": {"another"}, "state": {"guess"}}, 404),
			w.back("/", url.Values{"code": {"another"}}, 404),
			w.back("/favicon.ico", url.Values{"code": {"another"}, "state": {state}}, 404),
			w.back("/", url.Values{"code": {"the-code"}, "state": {state}}, 200),
			w.back("/", url.Values{"code": {"another"}, "state": {state}}, 200))
	}
	if err := w.run(); err != nil {
		t.Error(err)
	}
}

func TestALoginThatFailsChangesNothing(t *testing.T) {
	for name, x := range map[string]struct {
		change func(w *loginWorld)
		say    string
	}{
		"the person says no": {func(w *loginWorld) {
			w.open = func(a string) error {
				w.browser(a)
				return w.back("/", url.Values{"error": {"access_denied"}, "state": {w.asked.Get("state")}}, 200)
			}
		}, "access_denied"},
		"nobody is there": {func(w *loginWorld) { w.wait, w.open = 50*time.Millisecond, func(string) error { return nil } }, "nobody"},
		"Google refuses the code": {func(w *loginWorld) {
			w.open = func(a string) error {
				w.browser(a)
				return w.back("/", url.Values{"code": {"old"}, "state": {w.asked.Get("state")}}, 200)
			}
		}, "invalid_grant"},
		"Google sends us elsewhere": {func(w *loginWorld) {
			elsewhere := httptest.NewServer(http.RedirectHandler(w.exchange, http.StatusTemporaryRedirect))
			w.t.Cleanup(elsewhere.Close)
			w.exchange = elsewhere.URL
		}, "307"},
		"another person":            {func(w *loginWorld) { w.claims = map[string]any{"sub": "2", "email": "someone@gmail.com"} }, "403"},
		"the phone app's audience":  {func(w *loginWorld) { w.claims = map[string]any{"aud": "web"} }, "403"},
		"the phone app's presenter": {func(w *loginWorld) { w.claims = map[string]any{"azp": "app"} }, "403"},
		"another nonce":             {func(w *loginWorld) { w.claims = map[string]any{"nonce": "x"} }, "403"},
		"no desktop client": {func(w *loginWorld) {
			w.googleOn("10.9.9.0/24")
			w.open = func(string) error { w.t.Error("the browser opened for nothing"); return nil }
		}, "--desktop"},
		"a server with another certificate": {func(w *loginWorld) {
			other := w.t.TempDir()
			_, _, _ = makeCerts(other, []string{"10.0.0.5", "box.local"}, time.Now())
			ca, _ := os.ReadFile(filepath.Join(other, "ca.pem"))
			w.write("config/tls/ca.pem", string(ca), 0o600)
			w.open = func(string) error { w.t.Error("the browser opened for nothing"); return nil }
		}, "certificate"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLoginWorld(t)
			w.write("config/login-token", "before", 0o600)
			x.change(w)
			err := w.run()
			if err == nil || !strings.Contains(err.Error(), x.say) {
				t.Errorf("error %v, want one with %q", err, x.say)
			}
			if err != nil && strings.Contains(err.Error(), deskSecret) {
				t.Error("the secret is in the message")
			}
			if w.kept() != "before" || w.live() != 1 {
				t.Error("something changed:", w.kept(), w.live())
			}
		})
	}
}

// Otherwise it would work for 90 days with nobody holding it.
func TestATokenThatCannotBeKeptIsEnded(t *testing.T) {
	w := newLoginWorld(t)
	w.admitted = func() { w.write("config/login-token/in-the-way", "", 0o600) }
	if err := w.run(); err == nil {
		t.Error("no error")
	}
	if w.live() != 1 {
		t.Error("the new token still works")
	}
}

func TestALoginWhoseAnswerIsLost(t *testing.T) {
	w := newLoginWorld(t)
	w.lose = 1
	if err := w.run(); err != nil || w.st(w.kept()) != 200 || w.live() != 2 {
		t.Error("lost once:", err, w.live())
	}
	w = newLoginWorld(t)
	w.lose = 2
	if err := w.run(); err == nil || w.kept() != "" || w.live() != 1 {
		t.Error("lost twice:", err, w.live())
	}
}

// Without the guard this ends the test run itself.
func TestCtrlCDoesNotLeaveATokenBehind(t *testing.T) {
	w := newLoginWorld(t)
	w.admitted = func() {
		for _, s := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
			if err := syscall.Kill(os.Getpid(), s); err != nil {
				t.Error(err)
			}
		}
	}
	if err := w.run(); err != nil || w.st(w.kept()) != 200 {
		t.Error(err)
	}
}

func TestALoginFileThatCannotBeReadStays(t *testing.T) {
	w := newLoginWorld(t)
	w.write("config/login-token", "before", 0o000)
	if err := w.run(); err == nil || w.live() != 1 {
		t.Error("error", err, "and", w.live()-1, "new tokens")
	}
}

func TestTwoLoginsLeaveOneToken(t *testing.T) {
	w := newLoginWorld(t)
	answer := w.open
	w.open = func(a string) error { // the second one starts and ends while the first waits for the person
		w.open = answer
		if err := w.run(); err != nil {
			t.Error("the second:", err)
		}
		return answer(a)
	}
	if err := w.run(); err != nil {
		t.Error("the first:", err)
	}
	if w.st(w.kept()) != 200 || w.live() != 2 {
		t.Error(w.live()-1, "tokens work, want only the kept one")
	}
}

// The same at the narrowest point, where a second login must wait until the first has saved its token.
func TestALoginHoldsTheLockWhileItSaves(t *testing.T) {
	w := newLoginWorld(t)
	held := false
	w.admitted = func() {
		f, err := os.Open(w.cfg.loginFile() + ".lock")
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		held = errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK)
	}
	if err := w.run(); err != nil || !held {
		t.Error("held:", held, err)
	}
}

func TestABrowserThatStaysOpenHoldsNothingUp(t *testing.T) {
	w := newLoginWorld(t)
	closed := make(chan struct{})
	defer close(closed)
	answer := w.open
	w.open = func(a string) error { err := answer(a); <-closed; return err }
	done := make(chan error, 1)
	go func() { done <- w.run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("still waiting for the browser")
	}
}

// The same rule as below, at the server itself.
func TestWhoMaySignInFromWhere(t *testing.T) {
	w := newLoginWorld(t)
	cert, err := w.cfg.loadServerCert()
	if err != nil {
		t.Fatal(err)
	}
	const home, here, away = "10.9.9.7:5", "127.0.0.1:5", "203.0.113.5:5"
	for _, x := range []struct {
		from, aud, azp string
		want           int
	}{
		{home, "web", "app", 204}, {home, "desk", "desk", 403}, {home, "web", "desk", 403}, {home, "desk", "app", 403},
		{here, "desk", "desk", 204}, {here, "web", "app", 403}, {here, "web", "desk", 403}, {here, "desk", "app", 403},
		{away, "desk", "desk", 403}, {away, "web", "app", 403},
	} {
		tok, ch := "rcd_"+randomB64(32), newChallenge(time.Now())
		b, _ := json.Marshal(map[string]string{"challenge": ch, "name": "n", "id_token": w.google.sign(
			map[string]any{"aud": x.aud, "azp": x.azp, "nonce": pairingNonce(cert.Certificate[0], ch, tok)})})
		r := httptest.NewRequest("POST", v1Prefix+"/pairing", bytes.NewReader(b))
		r.TLS, r.RemoteAddr = &tls.ConnectionState{}, x.from
		r.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		if w.s.ServeHTTP(rec, r); rec.Code != x.want {
			t.Errorf("%v: %d %s", x, rec.Code, rec.Body)
		}
	}
}

// Any program anywhere can ask Google with the desktop client.
func TestTheDesktopClientIsForThisComputer(t *testing.T) {
	g := googleFile{Web: "web", Android: "app", Desktop: "desk", DesktopSecret: "x", Home: []netip.Prefix{netip.MustParsePrefix("10.1.2.0/24")}}
	phone, desk := client{"web", "app"}, client{"desk", "desk"}
	for remote, want := range map[string][]client{
		"127.0.0.1:5": {desk}, "[::1]:5": {desk}, "[::ffff:127.0.0.1]:5": {desk}, "10.1.2.9:5": {phone},
		"10.1.3.9:5": nil, "203.0.113.5:5": nil, "": nil, "localhost:5": nil,
	} {
		if got := g.clients(remote); !slices.Equal(got, want) {
			t.Errorf("%q may use %v, want %v", remote, got, want)
		}
	}
	g.Desktop = ""
	if got := g.clients("127.0.0.1:5"); got != nil {
		t.Error("none set up, but this computer may use", got)
	}
}

func TestGoogleSetTakesTheDesktopFile(t *testing.T) {
	w := newV1World(t)
	const id = "1-d.apps.googleusercontent.com"
	run := func(file string) int {
		w.write("desktop.json", file, 0o600)
		return googleCommand(w.s.cfg, []string{"set", "--web", "1-w.apps.googleusercontent.com", "--android", "1-a.apps.googleusercontent.com",
			"--email", "owner@gmail.com", "--home", "10.1.2.0/24", "--desktop", filepath.Join(w.root, "desktop.json")})
	}
	for name, file := range map[string]string{
		"not JSON":            "x",
		"no secret":           `{"installed":{"client_id":"` + id + `"}}`,
		"no id":               `{"installed":{"client_secret":"x"}}`,
		"the secret as id":    `{"installed":{"client_id":"GOCSPX-abc","client_secret":"x"}}`,
		"a web client's file": `{"web":{"client_id":"` + id + `","client_secret":"x"}}`,
		"the web client":      `{"installed":{"client_id":"1-w.apps.googleusercontent.com","client_secret":"x"}}`,
		"the Android client":  `{"installed":{"client_id":"1-a.apps.googleusercontent.com","client_secret":"x"}}`,
	} {
		if run(file) != 2 {
			t.Error("taken:", name)
		}
	}
	if _, on := w.s.google(); on {
		t.Fatal("a refused command wrote the file")
	}
	if run(`{"installed":{"client_id":"`+id+`","client_secret":"x","redirect_uris":["http://localhost"]}}`) != 0 {
		t.Fatal("refused a good one")
	}
	kept := func() bool { g, on := w.s.google(); return on && g.Desktop == id && g.DesktopSecret == "x" }
	if !kept() {
		t.Error("not read back")
	}
	again := func(web, android string) int {
		return googleCommand(w.s.cfg, []string{"set", "--web", web, "--android", android, "--email", "owner@gmail.com", "--home", "10.1.3.0/24"})
	}
	if again("1-w.apps.googleusercontent.com", "1-a.apps.googleusercontent.com") != 0 || !kept() {
		t.Error("a new home range lost the desktop client")
	}
	if again("1-w.apps.googleusercontent.com", id) != 2 || !kept() {
		t.Error("took the desktop client for the Android one")
	}
	if again("2-w.apps.googleusercontent.com", "2-a.apps.googleusercontent.com") != 0 || kept() {
		t.Error("kept the client of another project")
	}
}

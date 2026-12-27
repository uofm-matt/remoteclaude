package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// `rcgo login` signs this computer in with Google, as the app does a phone. What runs here then
// uses the same API as the phone, with a token of its own that ends after 90 days as well.

func (c *Config) loginFile() string {
	return filepath.Join(filepath.Dir(c.deviceFile()), "login-token")
}

type login struct {
	cfg      *Config
	page     string // where Google asks the person
	exchange string // where it gives the ID token
	open     func(address string) error
	wait     time.Duration // for the person
}

func loginCommand(cfg *Config, args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: rcgo login   (opens the browser, and keeps the token in "+cfg.loginFile()+")")
		return 2
	}
	l := login{cfg, "https://accounts.google.com/o/oauth2/v2/auth", "https://oauth2.googleapis.com/token", openBrowser, challengeLife}
	if err := l.run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, "not signed in:", err)
		return 1
	}
	fmt.Println("Signed in for 90 days. The token is in", cfg.loginFile())
	return 0
}

func openBrowser(address string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", address).Run()
	}
	return exec.Command("xdg-open", address).Run()
}

func (l login) run(ctx context.Context) error {
	g, on := (&Server{cfg: l.cfg}).google()
	if !on || g.Desktop == "" {
		return errors.New("not set up: run `rcgo google set` with --desktop")
	}
	api, err := newLocalAPI(l.cfg)
	if err != nil {
		return err
	}
	tok := "rcd_" + randomB64(32)
	var start struct{ Challenge string }
	cert, err := api.pairing(ctx, "GET", tok, nil, &start)
	if err != nil {
		return err
	}
	idToken, err := l.askGoogle(ctx, g, pairingNonce(cert, start.Challenge, tok))
	if err != nil {
		return err
	}
	unlock, err := lockFile(l.cfg.loginFile()) // or two logins at once would both end the same old token
	if err != nil {
		return err
	}
	defer unlock()
	old, err := os.ReadFile(l.cfg.loginFile())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err // replacing it would leave a token that works and that nobody is told about
	}
	name, _ := os.Hostname()
	in := map[string]string{"challenge": start.Challenge, "id_token": idToken, "name": "rcgo login on " + name}
	// From here the token may work, for 90 days. It is saved or ended, and Ctrl-C waits for that.
	signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Reset(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	_, err = api.pairing(ctx, "POST", tok, in, nil)
	if _, lost := errors.AsType[*url.Error](err); lost { // the server takes the same call again
		_, err = api.pairing(ctx, "POST", tok, in, nil)
	}
	if err == nil {
		err = writeAtomic(l.cfg.loginFile(), ".login-", []byte(tok+"\n"))
	}
	if err != nil {
		return errors.Join(err, api.end(ctx, tok))
	}
	if was := strings.TrimSpace(string(old)); was != "" {
		if err := api.end(ctx, was); err != nil {
			fmt.Fprintln(os.Stderr, "the token from before still works, see `rcgo token list`:", err)
		}
	}
	return nil
}

// askGoogle has the person sign in in the browser and returns Google's ID token. The browser brings
// the answer back to a port that only this computer can reach.
func (l login) askGoogle(ctx context.Context, g googleFile, nonce string) (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	back := "http://" + ln.Addr().String()
	state, verifier := randomB64(16), randomB64(32)
	answer := make(chan url.Values, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// anything in the browser can call this port, and only Google's page was told the state
		if r.URL.Path != "/" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		fmt.Fprintln(w, "Google has answered. You can close this page and go back to the terminal.")
		select {
		case answer <- q:
		default: // the page was loaded again
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer func() { // lets the browser have the page first
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	sum := sha256.Sum256([]byte(verifier))
	address := l.page + "?" + url.Values{
		"client_id": {g.Desktop}, "redirect_uri": {back}, "response_type": {"code"}, "scope": {"openid email"},
		"state": {state}, "nonce": {nonce}, "prompt": {"select_account"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}.Encode()
	fmt.Println("Sign in with Google in the browser. If it does not open, go to:\n" + address)
	go func() { // some openers stay until the browser is closed
		if err := l.open(address); err != nil {
			fmt.Fprintln(os.Stderr, "the browser did not open:", err)
		}
	}()
	select {
	case q := <-answer:
		if q.Get("code") == "" {
			return "", fmt.Errorf("Google said %q", q.Get("error"))
		}
		return l.redeem(ctx, g, q.Get("code"), verifier, back)
	case <-time.After(l.wait):
		return "", errors.New("nobody signed in within " + l.wait.String())
	}
}

// redeem trades the code for the ID token. The answer also holds an access token and a refresh
// token, which are not kept.
func (l login) redeem(ctx context.Context, g googleFile, code, verifier, back string) (string, error) {
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {g.Desktop}, "client_secret": {g.DesktopSecret},
		"code": {code}, "code_verifier": {verifier}, "redirect_uri": {back}}
	r, err := http.NewRequestWithContext(ctx, "POST", l.exchange, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(r)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var a struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
		Why     string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&a); err != nil || a.IDToken == "" {
		return "", fmt.Errorf("Google gave no ID token: %s %q %q", resp.Status, a.Error, a.Why)
	}
	return a.IDToken, nil
}

// localAPI talks to the server on this computer, and to nobody without our certificate.
type localAPI struct {
	address string
	client  *http.Client
}

var errNoToken = errors.New("the server does not know the token")

func newLocalAPI(cfg *Config) (a localAPI, err error) {
	ca, err := os.ReadFile(filepath.Join(cfg.TLSDir, "ca.pem"))
	if err != nil {
		return a, err
	}
	trusted := x509.NewCertPool()
	if !trusted.AppendCertsFromPEM(ca) {
		return a, errors.New("ca.pem holds no certificate")
	}
	return localAPI{
		fmt.Sprintf("https://127.0.0.1:%d%s", cfg.TLSPort, v1Prefix),
		// a Transport of its own has no proxy
		&http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: trusted, MinVersion: tls.VersionTLS13}}},
	}, nil
}

// end makes a token stop working. One that the server does not know has ended already.
func (a localAPI) end(ctx context.Context, tok string) error {
	if _, err := a.pairing(ctx, "DELETE", tok, nil, nil); !errors.Is(err, errNoToken) {
		return err
	}
	return nil
}

// pairing makes one of the three pairing calls and returns the certificate the server showed.
func (a localAPI) pairing(ctx context.Context, method, tok string, in, out any) (cert []byte, err error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, a.address+"/pairing", body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, err := a.client.Do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		var p struct{ Detail string }
		_ = json.Unmarshal(b, &p)
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, fmt.Errorf("%w: %s", errNoToken, p.Detail)
		}
		return nil, fmt.Errorf("the server said %d: %s", resp.StatusCode, p.Detail)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return nil, err
		}
	}
	return resp.TLS.PeerCertificates[0].Raw, nil
}

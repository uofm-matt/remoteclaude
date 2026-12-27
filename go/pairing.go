package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Pairing with Google. The phone makes its device token itself and shows it in Authorization,
// as in every other call. A Google sign-in whose nonce names that token makes it a live one.

const challengeLife = 5 * time.Minute

var newToken = regexp.MustCompile(`^rcd_[A-Za-z0-9_-]{43}$`)

// googleFile is google.json, written by `rcgo google set`.
type googleFile struct {
	Web     string         `json:"web_client"`
	Android string         `json:"android_client"`
	Email   string         `json:"email"`    // whose first sign-in is taken as the owner
	Home    []netip.Prefix `json:"home"`     // where a new phone may pair
	NotHome []netip.Addr   `json:"not_home"` // the router, and any host outside the house on the same network

	// For `rcgo login`. Google asks for the secret and says a desktop app cannot keep one, so no
	// check may count on it.
	Desktop       string `json:"desktop_client,omitempty"`
	DesktopSecret string `json:"desktop_secret,omitempty"`
}

func (c *Config) googleFile() string {
	return filepath.Join(filepath.Dir(c.deviceFile()), "google.json")
}

func (s *Server) google() (g googleFile, on bool) {
	b, err := os.ReadFile(s.cfg.googleFile())
	if err != nil {
		return g, false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields() // a misspelled not_home would make the router home
	// Valid too, because Decode alone stops where the first value ends
	return g, json.Valid(b) && d.Decode(&g) == nil && g.check() == nil
}

// check holds for the command and for a file written by hand.
func (g googleFile) check() error {
	if g.Web == "" || g.Android == "" || g.Web == g.Android {
		return errors.New("two different client ids are needed")
	}
	if (g.Desktop == "") != (g.DesktopSecret == "") || g.Desktop != "" && (g.Desktop == g.Web || g.Desktop == g.Android) {
		return errors.New("the desktop client is a third client id and comes with its secret")
	}
	if !googleVouchesFor(g.Email) {
		return fmt.Errorf("not a gmail.com address: %q", g.Email)
	}
	if len(g.Home) == 0 {
		return errors.New("no home network")
	}
	for _, p := range g.Home {
		// loopback is this computer alone, which the tests use
		if a := p.Addr(); !a.Is4() || !a.IsPrivate() && !a.IsLoopback() || p.Bits() < 16 {
			return fmt.Errorf("home has to be private IPv4 ranges of /16 or smaller, not %s", p)
		}
	}
	for _, a := range g.NotHome {
		if !slices.ContainsFunc(g.Home, func(p netip.Prefix) bool { return p.Contains(a) }) {
			return fmt.Errorf("%s is not in the home network, so it needs no exception", a)
		}
	}
	return nil
}

// googleVouchesFor is true for an address that only Google can hand out. For any other one a Google
// account can claim it without still owning it.
func googleVouchesFor(email string) bool {
	name, ok := strings.CutSuffix(strings.ToLower(email), "@gmail.com")
	return ok && name != ""
}

func (g googleFile) atHome(remote string) bool {
	ap, err := netip.ParseAddrPort(remote)
	ip := ap.Addr().Unmap()
	return err == nil && !slices.ContainsFunc(g.NotHome, func(a netip.Addr) bool { return a.Unmap() == ip }) && slices.ContainsFunc(g.Home, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// client is who may show a sign-in: its audience and its presenter.
type client struct{ aud, azp string }

// clients are the ones a caller at this address may use. Google names our Android client for our
// app only, but any program anywhere can use the desktop one, so that is for this computer alone.
func (g googleFile) clients(remote string) (cs []client) {
	if g.atHome(remote) {
		cs = append(cs, client{g.Web, g.Android})
	}
	if ap, err := netip.ParseAddrPort(remote); err == nil && ap.Addr().Unmap().IsLoopback() && g.Desktop != "" {
		cs = append(cs, client{g.Desktop, g.Desktop})
	}
	return cs
}

// mayPair lets the two pairing calls show a token the server does not know yet.
func (s *Server) mayPair(r *http.Request, tok string) bool {
	_, on := s.google()
	return on && r.URL.Path == v1Prefix+"/pairing" && newToken.MatchString(tok) &&
		(r.Method == http.MethodGet || r.Method == http.MethodPost)
}

var pairing = struct {
	secret [32]byte // made at start, so a restart ends every open challenge
	keys   *keySet
}{
	secret: func() (b [32]byte) { rand.Read(b[:]); return b }(),
	keys: &keySet{url: "https://www.googleapis.com/oauth2/v3/certs", now: time.Now, client: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}},
}

func challengeMAC(b []byte) []byte {
	m := hmac.New(sha256.New, pairing.secret[:])
	m.Write(b)
	return m.Sum(nil)
}

// newChallenge is a time and its MAC, so asking for one stores nothing.
func newChallenge(now time.Time) string {
	b := binary.BigEndian.AppendUint64(nil, uint64(now.UnixNano()))
	return base64.RawURLEncoding.EncodeToString(append(b, challengeMAC(b)...))
}

func freshChallenge(c string, now time.Time) bool {
	b, err := base64.RawURLEncoding.Strict().DecodeString(c)
	if err != nil || len(b) != 40 || !hmac.Equal(b[8:], challengeMAC(b[:8])) {
		return false
	}
	age := now.Sub(time.Unix(0, int64(binary.BigEndian.Uint64(b[:8]))))
	return age >= 0 && age < challengeLife
}

// pairingNonce holds the certificate the phone saw, so another machine cannot pass a sign-in on.
func pairingNonce(cert []byte, challenge, tok string) string {
	c := sha256.Sum256(cert)
	sum := sha256.Sum256([]byte(hex.EncodeToString(c[:]) + "\n" + challenge + "\n" + hashOf(tok)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (s *Server) v1Challenge(w http.ResponseWriter, r *http.Request, q url.Values) {
	if !s.onlyQuery(w, r, q) {
		return
	}
	g, on := s.google()
	switch {
	case !on:
		s.problem(w, r, 404, "sign-in with Google is not set up on this computer", false)
	case len(g.clients(r.RemoteAddr)) == 0:
		s.problem(w, r, 403, "a phone signs in only on the home network, with Tailscale off", false)
	case pairing.keys.ready(r.Context()) != nil:
		s.problem(w, r, 409, "the computer cannot reach Google now", false)
	default:
		s.v1JSON(w, 200, map[string]string{"google_client_id": g.Web, "challenge": newChallenge(time.Now())})
	}
}

var errEnded, errNotOwner = errors.New("this token has ended"), errors.New("not the owner")

func (s *Server) v1Pair(w http.ResponseWriter, r *http.Request, q url.Values) {
	var in struct {
		Challenge string `json:"challenge"`
		IDToken   string `json:"id_token"`
		Name      string `json:"name"`
	}
	if !s.onlyQuery(w, r, q) || !s.decodeBody(w, r, &in) {
		return
	}
	if in.Challenge == "" || len(in.Challenge) > 200 || in.IDToken == "" || len(in.IDToken) > maxIDToken {
		s.problem(w, r, 400, "challenge or id_token is missing or too long", false)
		return
	}
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 100 || strings.ContainsFunc(in.Name, unicode.IsControl) {
		s.problem(w, r, 400, "name has to be 1 to 100 characters, none of them a control character", false)
		return
	}
	g, on := s.google()
	tok := bearer(r)
	cert, certErr := s.cfg.loadServerCert()
	switch {
	case !on:
		s.problem(w, r, 404, "sign-in with Google is not set up on this computer", false)
		return
	case s.deviceFor(tok): // sent again after a lost answer
		s.v1NoContent(w)
		return
	case len(g.clients(r.RemoteAddr)) == 0:
		s.problem(w, r, 403, "a phone signs in only on the home network, with Tailscale off", false)
		return
	case !freshChallenge(in.Challenge, time.Now()):
		s.problem(w, r, 409, "this sign-in took too long, start again", false)
		return
	case certErr != nil:
		s.problem(w, r, 409, "the computer cannot read its certificate now", false)
		return
	}
	who, err := pairing.keys.verify(r.Context(), in.IDToken, g.clients(r.RemoteAddr), pairingNonce(cert.Certificate[0], in.Challenge, tok))
	code, why := 403, "Google did not vouch for the owner of this computer"
	switch {
	case errors.Is(err, errNoKeys):
		code, why = 409, "the computer cannot reach Google now"
	case errors.Is(err, errClock):
		code, why = 409, "this computer's clock and Google's differ too much"
	case err == nil:
		switch err = s.admit(g, who, tok, in.Name); {
		case errors.Is(err, errEnded):
			code, why = 409, "this token has ended, start again"
		case err != nil && !errors.Is(err, errNotOwner):
			code, why = 507, "the device list cannot be written"
		}
	}
	if err != nil {
		logEvent("pair", strconv.Quote(in.Name), err.Error())
		s.problem(w, r, code, why, false)
		return
	}
	logEvent("pair", strconv.Quote(in.Name), "ok")
	s.v1NoContent(w)
}

// admit is the only way in, and it only ever adds. Everything is decided under the file lock.
func (s *Server) admit(g googleFile, who claims, tok, name string) error {
	sum := hashOf(tok)
	return updateDevices(s.cfg.deviceFile(), func(f *deviceFile) error {
		// g was read before Google was asked, and who and the caller's address were held against it
		if now, on := s.google(); !on || !reflect.DeepEqual(now, g) {
			return errNotOwner
		}
		// another address in google.json means another owner: the old account may be the stolen one
		if !strings.EqualFold(f.OwnerEmail, g.Email) {
			f.Owner, f.OwnerEmail = "", g.Email
		}
		vouched := who.Verified == true || who.Verified == "true" // Google vouches for gmail.com
		first := f.Owner == "" && vouched && strings.EqualFold(who.Email, g.Email)
		if !first && who.Sub != f.Owner {
			return errNotOwner
		}
		for _, d := range f.Devices {
			switch {
			case d.Ended == sum, d.SHA256 == sum && !time.Now().Before(d.end()):
				return errEnded
			case d.SHA256 == sum:
				return nil // two of the same at once
			}
		}
		f.Owner = who.Sub
		f.Devices = append(f.Devices, device{ID: randomB64(6), Name: name, SHA256: sum, Created: time.Now().UTC().Format(time.RFC3339)})
		return nil
	})
}

// v1Unpair ends the token that asks.
func (s *Server) v1Unpair(w http.ResponseWriter, r *http.Request, q url.Values) {
	if !s.onlyQuery(w, r, q) {
		return
	}
	sum := hashOf(bearer(r))
	if err := updateDevices(s.cfg.deviceFile(), func(f *deviceFile) error {
		if i := slices.IndexFunc(f.Devices, func(d device) bool { return d.SHA256 == sum }); i >= 0 {
			f.Devices[i].revoke()
		}
		return nil
	}); err != nil {
		s.problem(w, r, 507, "the device list cannot be written", false)
		return
	}
	s.v1NoContent(w)
}

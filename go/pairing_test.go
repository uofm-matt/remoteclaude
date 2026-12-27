package main

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type google struct {
	t   *testing.T
	key *rsa.PrivateKey
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func fakeGoogle(t *testing.T) google {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kid": "k1", "kty": "RSA", "alg": "RS256",
			"use": "sig", "n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())}}})
	}))
	was := pairing.keys
	pairing.keys = &keySet{url: srv.URL, client: srv.Client(), now: time.Now}
	t.Cleanup(func() { pairing.keys = was; srv.Close() })
	return google{t, k}
}

func (g google) sign(change map[string]any) string {
	c := map[string]any{"iss": "https://accounts.google.com", "aud": "web", "azp": "app", "sub": "1001",
		"email": "owner@gmail.com", "email_verified": true, "iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range change {
		c[k] = v
	}
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1"})
	b, _ := json.Marshal(c)
	signed := b64(h) + "." + b64(b)
	sum := sha256.Sum256([]byte(signed))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, g.key, crypto.SHA256, sum[:])
	return signed + "." + b64(sig)
}

func (w *v1World) as(tok, method, path string, body any) (int, string) {
	w.t.Helper()
	b, _ := json.Marshal(body)
	r, _ := http.NewRequest(method, w.url+path, bytes.NewReader(b))
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := w.client.Do(r)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.String()
}

func (w *v1World) googleOn(home string) {
	b, _ := json.Marshal(googleFile{Web: "web", Android: "app", Email: "owner@gmail.com",
		Home: []netip.Prefix{netip.MustParsePrefix(home)}})
	w.write("config/google.json", string(b), 0o600)
}

func newCert() (der, file []byte) {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	c := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"box.home.arpa"}, NotAfter: time.Now().Add(time.Hour)}
	der, _ = x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	key, _ := x509.MarshalPKCS8PrivateKey(k)
	return der, append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})...)
}

// certified gives the world a certificate, as the phone would see it.
func (w *v1World) certified() []byte {
	der, file := newCert()
	w.write("config/server.pem", string(file), 0o600)
	w.s.cfg.TLSDir = filepath.Join(w.root, "config")
	return der
}

func (w *v1World) challenge(tok string) string {
	w.t.Helper()
	code, body := w.as(tok, "GET", "/pairing", nil)
	var a struct{ Challenge string }
	if json.Unmarshal([]byte(body), &a); code != 200 || a.Challenge == "" {
		w.t.Fatal("no challenge:", code, body)
	}
	return a.Challenge
}

func (w *v1World) pair(tok, ch, id string) int {
	c, _ := w.as(tok, "POST", "/pairing", map[string]string{"challenge": ch, "id_token": id, "name": "phone"})
	return c
}
func (w *v1World) st(tok string) int { c, _ := w.as(tok, "GET", "/status", nil); return c }

// revoke is the real command, for the one token.
func (w *v1World) revoke(tok string) {
	w.t.Helper()
	f, _ := readDevices(w.s.cfg.deviceFile())
	i := slices.IndexFunc(f.Devices, func(d device) bool { return d.SHA256 == hashOf(tok) })
	if i < 0 || tokenCommand(w.s.cfg, []string{"revoke", f.Devices[i].ID}) != 0 {
		w.t.Fatal("cannot revoke")
	}
}
func fresh() string { return "rcd_" + randomB64(32) }

func TestPairingWithGoogle(t *testing.T) {
	w, g := newV1World(t), fakeGoogle(t)
	mac := w.certified()
	other2, _ := newCert()
	want := func(name string, got, want int) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %d, want %d", name, got, want)
		}
	}
	phone, thief := fresh(), fresh()
	get := func(tok, method string) int { c, _ := w.as(tok, method, "/pairing", nil); return c }
	want("not set up, new token", get(phone, "GET"), 401)
	want("not set up, known token", get(v1TestToken, "GET"), 404)
	w.googleOn("127.0.0.0/24")
	want("no token", get("", "GET"), 401)
	want("a token too short to be random", get("rcd_short", "GET"), 401)
	want("a new token elsewhere", w.st(phone), 401)
	want("a new token cannot end one", get(phone, "DELETE"), 401)

	ch := w.challenge(phone)
	good := map[string]any{"nonce": pairingNonce(mac, ch, phone)}
	for name, x := range map[string]struct {
		change map[string]any
		code   int
	}{
		"another person":         {map[string]any{"sub": "2002", "email": "someone@gmail.com"}, 403},
		"address not verified":   {map[string]any{"email_verified": false}, 403},
		"a service account":      {map[string]any{"sub": "3003", "email": "x@p.iam.gserviceaccount.com", "azp": "3003"}, 403},
		"another app":            {map[string]any{"azp": "other"}, 403},
		"another audience":       {map[string]any{"aud": "other"}, 403},
		"no nonce":               {map[string]any{"nonce": ""}, 403},
		"meant for another host": {map[string]any{"nonce": pairingNonce(other2, ch, phone)}, 403},
		"run out":                {map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}, 409},
		"from the future":        {map[string]any{"iat": time.Now().Add(time.Hour).Unix()}, 409},
	} {
		all := map[string]any{"nonce": good["nonce"]}
		for k, v := range x.change {
			all[k] = v
		}
		want(name, w.pair(phone, ch, g.sign(all)), x.code)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	want("signed by someone else", w.pair(phone, ch, google{t, other}.sign(good)), 403)
	id, firstCh := g.sign(good), ch
	want("a stolen sign-in with the thief's token", w.pair(thief, ch, id), 403)
	want("nothing stored yet", w.st(phone), 401)
	want("the owner", w.pair(phone, ch, id), 204)
	want("now live", w.st(phone), 200)
	f, _ := readDevices(w.s.cfg.deviceFile())
	made := f.Devices[1].Created
	want("sent again", w.pair(phone, ch, id), 204)
	if f, _ = readDevices(w.s.cfg.deviceFile()); f.Devices[1].Created != made || len(f.Devices) != 2 || f.Owner != "1001" {
		t.Error("sending again changed the list, or the owner was not kept", f)
	}
	ch = w.challenge(thief)
	want("same address, another account", w.pair(thief, ch, g.sign(map[string]any{"sub": "4004", "nonce": pairingNonce(mac, ch, thief)})), 403)
	c, _ := w.as(thief, "POST", "/pairing", map[string]string{"challenge": ch, "name": "x\x1b[2K",
		"id_token": g.sign(map[string]any{"nonce": pairingNonce(mac, ch, thief)})})
	want("a name that hides its row", c, 400)

	// signing in again is pairing again, and the old token ends itself
	next := fresh()
	first := g.sign(map[string]any{"nonce": good["nonce"]})
	ch = w.challenge(next)
	want("again", w.pair(next, ch, g.sign(map[string]any{"nonce": pairingNonce(mac, ch, next)})), 204)
	want("the old one ends", get(phone, "DELETE"), 204)
	want("and is over", w.st(phone), 401)
	want("the new one is live", w.st(next), 200)
	want("the ended one cannot be sent back in", w.pair(phone, firstCh, first), 409)

	for _, made := range []string{time.Now().Add(-tokenLife).UTC().Format(time.RFC3339), "soon", ""} {
		f, _ := readDevices(w.s.cfg.deviceFile())
		k := slices.IndexFunc(f.Devices, func(d device) bool { return d.SHA256 == hashOf(next) })
		keep := f.Devices[k].Created
		f.Devices[k].Created = made
		_ = saveDevices(w.s.cfg.deviceFile(), f)
		want("ended: "+made, w.st(next), 401)
		f.Devices[k].Created = keep
		_ = saveDevices(w.s.cfg.deviceFile(), f)
	}
	w.googleOn("10.9.9.0/24")
	want("away: no challenge for a new phone", get(thief, "GET"), 403)
	want("away: none for a live one", get(next, "GET"), 403)
	want("away: a paired phone does not notice", w.st(next), 200)
	w.googleOn("127.0.0.0/24")
	pairing.keys = &keySet{url: "http://127.0.0.1:1", client: http.DefaultClient, now: time.Now}
	want("Google out of reach", get(thief, "GET"), 409)
	want("and a paired phone does not notice", w.st(next), 200)
}

// The attacks that worked on earlier versions of this.
func TestARevokeIsFinal(t *testing.T) {
	w, g := newV1World(t), fakeGoogle(t)
	mac := w.certified()
	w.googleOn("127.0.0.0/24")
	signIn := func(tok string) (string, string) {
		ch := w.challenge(tok)
		return ch, g.sign(map[string]any{"nonce": pairingNonce(mac, ch, tok)})
	}
	for range 20 {
		tok, other := fresh(), fresh()
		ch, id := signIn(tok)
		ch2, id2 := signIn(tok) // a second sign-in for the same token
		if a, b := w.pair(tok, ch, id), w.pair(tok, ch2, id2); a != 204 || b != 204 {
			t.Fatal(a, b)
		}
		var stop atomic.Bool
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				for !stop.Load() {
					switch i % 4 {
					case 0:
						w.pair(tok, ch, id)
					case 1:
						w.pair(tok, ch2, id2)
					case 2:
						_ = updateDevices(w.s.cfg.deviceFile(), func(f *deviceFile) error { return nil })
					case 3:
						c, i := signIn(other)
						w.pair(other, c, i)
					}
				}
			})
		}
		time.Sleep(20 * time.Millisecond)
		w.revoke(tok)
		time.Sleep(30 * time.Millisecond)
		stop.Store(true)
		wg.Wait()
		if a, b, c := w.pair(tok, ch, id), w.pair(tok, ch2, id2), w.st(tok); a != 409 || b != 409 || c != 401 {
			t.Fatal("a revoked token is back", a, b, c)
		}
		if w.st(other) != 200 {
			t.Fatal("the revoke lost another phone")
		}
	}
	f, _ := readDevices(w.s.cfg.deviceFile())
	for _, d := range f.Devices {
		if d.Ended != "" && d.SHA256 != "" {
			t.Error("an older server would still take", d.ID)
		}
	}
}

func TestAnotherMachineCannotPassASignInOn(t *testing.T) {
	w, g := newV1World(t), fakeGoogle(t)
	w.certified()
	w.googleOn("127.0.0.0/24")
	twin, _ := newCert() // the same name, another key
	tok := fresh()
	ch := w.challenge(tok) // asked for by the other machine, which shows it to the phone as its own
	id := g.sign(map[string]any{"nonce": pairingNonce(twin, ch, tok)})
	if a, b := w.pair(tok, ch, id), w.st(tok); a != 403 || b != 401 {
		t.Error(a, b)
	}
}

func TestAGoogleOutageUsesTheKeysAtHand(t *testing.T) {
	fetches, down, now := 0, false, time.Now()
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetches++
		if down {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("Cache-Control", "max-age=3600")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kid": "k1", "kty": "RSA", "alg": "RS256",
			"use": "sig", "n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())}}})
	}))
	defer srv.Close()
	s := &keySet{url: srv.URL, client: srv.Client(), now: func() time.Time { return now }}
	ready := func() error { return s.ready(t.Context()) }
	if ready() != nil || fetches != 1 {
		t.Fatal("first", fetches)
	}
	down, now = true, now.Add(2*time.Minute)
	if ready() != nil || fetches != 1 {
		t.Error("good keys were not used", fetches)
	}
	for range 10 {
		_, _ = s.key(t.Context(), "made-up")
	}
	if fetches != 2 {
		t.Error("made-up keys caused fetches:", fetches)
	}
	now = now.Add(2 * time.Hour)
	for range 10 {
		if ready() == nil {
			t.Error("old keys were used")
		}
	}
	if fetches != 3 {
		t.Error("an outage caused fetches:", fetches)
	}
}

func TestTheFirstSignInTakesBothFormsOfVerified(t *testing.T) {
	for v, code := range map[any]int{true: 204, "true": 204, false: 403, "false": 403, nil: 403} {
		w, g := newV1World(t), fakeGoogle(t)
		mac := w.certified()
		w.googleOn("127.0.0.0/24")
		tok := fresh()
		ch := w.challenge(tok)
		if c := w.pair(tok, ch, g.sign(map[string]any{"email_verified": v, "nonce": pairingNonce(mac, ch, tok)})); c != code {
			t.Error(v, c)
		}
	}
}

func TestTheRouterIsNotHome(t *testing.T) {
	g := googleFile{Home: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, NotHome: []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.1"), netip.MustParseAddr("192.0.2.250")}}
	for from, want := range map[string]bool{"192.0.2.50:5": true, "[::ffff:192.0.2.50]:5": true, "192.0.2.1:5": false, "192.0.2.250:5": false,
		"100.66.1.2:5": false, "198.51.100.7:5": false, "x": false} {
		if g.atHome(from) != want {
			t.Error(from)
		}
	}
}

func TestTwentyWritersLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if err := updateDevices(path, func(f *deviceFile) error {
				f.Devices = append(f.Devices, device{ID: fmt.Sprint(i), Created: time.Now().UTC().Format(time.RFC3339)})
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if f, err := readDevices(path); err != nil || len(f.Devices) != 20 {
		t.Error(len(f.Devices), err)
	}
}

// The same example is in the app's PairingTest.kt, so that the two sides cannot drift apart.
func TestTheNonceIsTheOneThePhoneWorksOut(t *testing.T) {
	if n := pairingNonce([]byte("certificate"), "challenge", "rcd_"+strings.Repeat("A", 43)); n != "-u5DpB3U_D_uwCeofbm59SGtje3MzIje9EI9thH-1nY" {
		t.Error(n)
	}
}

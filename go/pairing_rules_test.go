package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// backdate gives the token's entry another date, as if it had been made then.
func (w *v1World) backdate(tok, created string) {
	w.t.Helper()
	path, sum := w.s.cfg.deviceFile(), hashOf(tok)
	f, _ := readDevices(path)
	i := slices.IndexFunc(f.Devices, func(d device) bool { return d.SHA256 == sum || d.Ended == sum })
	if i < 0 {
		w.t.Fatal("no entry to backdate")
	}
	f.Devices[i].Created = created
	if err := saveDevices(path, f); err != nil {
		w.t.Fatal(err)
	}
}

// A token that is over stays over, however long ago that was and whatever has been written since.
func TestATokenThatIsOverStaysOver(t *testing.T) {
	w, g := newV1World(t), fakeGoogle(t)
	mac := w.certified()
	w.googleOn("127.0.0.0/24")
	signIn := func(tok string) int {
		ch := w.challenge(tok)
		return w.pair(tok, ch, g.sign(map[string]any{"nonce": pairingNonce(mac, ch, tok)}))
	}
	ago := func(days int) string { return time.Now().AddDate(0, 0, -days).UTC().Format(time.RFC3339) }
	for name, x := range map[string]struct {
		revoke  bool
		created string
	}{
		"ran out":                      {false, ago(91)},
		"ran out long ago":             {false, ago(400)},
		"revoked":                      {true, ago(1)},
		"revoked long ago":             {true, ago(400)},
		"revoked, a date nobody reads": {true, "soon"},
		"in use, a date nobody reads":  {false, "soon"},
	} {
		tok := fresh()
		if c := signIn(tok); c != 204 {
			t.Fatal(name, "could not pair:", c)
		}
		if x.revoke {
			w.revoke(tok)
		}
		w.backdate(tok, x.created)
		if c := signIn(fresh()); c != 204 { // another phone, so the list is written
			t.Fatal(name, "another phone could not pair:", c)
		}
		if c, st := signIn(tok), w.st(tok); c != 409 || st != 401 {
			t.Errorf("%s: pairing it again says %d and it then gets %d, want 409 and 401", name, c, st)
		}
	}
}

// Google was reached a moment ago, so a key it does not have is a forgery and not an outage.
func TestAnUnknownKeyIsNotAnOutage(t *testing.T) {
	w, g := newV1World(t), fakeGoogle(t)
	mac := w.certified()
	w.googleOn("127.0.0.0/24")
	tok := fresh()
	ch := w.challenge(tok)
	id := g.sign(map[string]any{"nonce": pairingNonce(mac, ch, tok)})
	_, rest, _ := strings.Cut(id, ".")
	forged := b64([]byte(`{"alg":"RS256","kid":"other"}`)) + "." + rest
	for range 2 {
		if c := w.pair(tok, ch, forged); c != 403 {
			t.Error("unknown key:", c, "want 403")
		}
	}
	if c := w.pair(tok, ch, id); c != 204 {
		t.Error("the real one after it:", c)
	}
}

// What the usage shows has to be taken.
func TestGoogleSetTakesItsOwnExample(t *testing.T) {
	home := regexp.MustCompile(`as in ([0-9./]+)`).FindStringSubmatch(googleUsage)
	if home == nil {
		t.Fatal("no example in the usage")
	}
	if _, err := parseGoogle([]string{"--web", "1-w.apps.googleusercontent.com", "--android", "1-a.apps.googleusercontent.com",
		"--email", "you@gmail.com", "--home", home[1]}, googleFile{}); err != nil {
		t.Error(err)
	}
}

// Another address in google.json means another owner: the old account may be the stolen one.
func TestAnotherAddressIsAnotherOwner(t *testing.T) {
	w, g := newV1World(t), fakeGoogle(t)
	mac := w.certified()
	w.googleOn("127.0.0.0/24")
	signIn := func(sub, email string) int {
		tok := fresh()
		ch := w.challenge(tok)
		return w.pair(tok, ch, g.sign(map[string]any{"sub": sub, "email": email, "nonce": pairingNonce(mac, ch, tok)}))
	}
	named := func(email string) {
		b, _ := os.ReadFile(w.s.cfg.googleFile())
		now := regexp.MustCompile(`"email":"[^"]*"`).ReplaceAllString(string(b), `"email":"`+email+`"`)
		w.write("config/google.json", now, 0o600)
	}
	for _, x := range []struct {
		named, sub, email string
		code              int
	}{
		{"owner@gmail.com", "", "owner@gmail.com", 403},
		{"owner@gmail.com", "1001", "owner@gmail.com", 204},
		{"new@gmail.com", "1001", "owner@gmail.com", 403},
		{"new@gmail.com", "2002", "new@gmail.com", 204},
		{"new@gmail.com", "1001", "owner@gmail.com", 403},
		{"New@Gmail.com", "2002", "renamed@gmail.com", 204}, // the same account under another address
	} {
		named(x.named)
		if c := signIn(x.sub, x.email); c != x.code {
			t.Errorf("set to %s, account %q signs in as %s: %d, want %d", x.named, x.sub, x.email, c, x.code)
		}
	}
}

// A token dated in the future would outlive its 90 days. A clock that is a little off is fine.
func TestATokenFromTheFutureIsNone(t *testing.T) {
	w := newV1World(t)
	for ahead, want := range map[time.Duration]int{time.Hour: 200, 48 * time.Hour: 401, 50 * tokenLife: 401} {
		w.backdate(v1TestToken, time.Now().Add(ahead).UTC().Format(time.RFC3339))
		if st := w.st(v1TestToken); st != want {
			t.Errorf("made %s from now: %d, want %d", ahead, st, want)
		}
	}
}

// google.json may be written by hand or copied. One that does not hold up turns the sign-in off.
func TestAGoogleFileThatDoesNotHoldUpIsOff(t *testing.T) {
	w := newV1World(t)
	const good = `{"web_client":"web","android_client":"app","email":"owner@gmail.com","home":["10.1.2.0/24"],"not_home":["10.1.2.1"]}`
	for name, change := range map[string][2]string{
		"no web client":         {`"web"`, `""`},
		"no android client":     {`"app"`, `""`},
		"a work address":        {"@gmail.com", "@example.com"},
		"no home":               {`["10.1.2.0/24"],"not_home":["10.1.2.1"]`, "[]"},
		"a home over IPv6":      {`["10.1.2.0/24"],"not_home":["10.1.2.1"]`, `["fd00::/64"]`},
		"everywhere":            {`"10.1.2.0/24"`, `"0.0.0.0/0"`},
		"everywhere over IPv6":  {`"10.1.2.0/24"`, `"::/0"`},
		"not_home misspelled":   {"not_home", "nothome"},
		"router not in home":    {`"10.1.2.1"`, `"10.1.3.1"`},
		"torn":                  {`"not_home":["10.1.2.1"]}`, ""},
		"desktop, no secret":    {`"not_home"`, `"desktop_client":"desk","not_home"`},
		"a secret for nobody":   {`"not_home"`, `"desktop_secret":"x","not_home"`},
		"closed too early":      {`,"not_home"`, `},"not_home"`},
		"a second one after it": {`"not_home":["10.1.2.1"]}`, `"not_home":["10.1.2.1"]}{"email":"new@gmail.com"}`},
	} {
		w.write("config/google.json", strings.Replace(good, change[0], change[1], 1), 0o600)
		if _, on := w.s.google(); on {
			t.Error("taken:", name)
		}
	}
	w.write("config/google.json", good, 0o600)
	if _, on := w.s.google(); !on {
		t.Error("the good one is off")
	}
}

// Only a token that works is told what is set up here.
func TestAStrangerIsNotToldAboutTheCertificate(t *testing.T) {
	w, _ := newV1World(t), fakeGoogle(t)
	w.certified()
	w.googleOn("127.0.0.0/24")
	tok := fresh()
	ch := w.challenge(tok)
	if err := os.Remove(filepath.Join(w.root, "config/server.pem")); err != nil {
		t.Fatal(err)
	}
	if c := w.pair(tok, ch, "x"); c != 409 {
		t.Error("no certificate:", c, "want 409")
	}
}

func TestAnyNameWithoutControlCharacters(t *testing.T) {
	w := newV1World(t)
	w.googleOn("127.0.0.0/24")
	w.certified()
	for name, want := range map[string]int{"My\u00a0phone": 204, "\U0001F469\u200d\U0001F4BB": 204, "\u200fphone": 204, "a\nb": 400, "a\x7f": 400, "a\u0085": 400} {
		c, _ := w.as(v1TestToken, "POST", "/pairing", map[string]string{"challenge": "x", "id_token": "x", "name": name})
		if c != want {
			t.Errorf("%q: %d, want %d", name, c, want)
		}
	}
}

func TestAChallengeIsOursAndFiveMinutesOld(t *testing.T) {
	now := time.Now()
	c := newChallenge(now)
	for age, want := range map[time.Duration]bool{-time.Second: false, 0: true, challengeLife - time.Second: true, challengeLife: false} {
		if freshChallenge(c, now.Add(age)) != want {
			t.Error(age, "old: taken is", !want)
		}
	}
	raw, _ := base64.RawURLEncoding.DecodeString(c)
	for i := range raw {
		raw[i] ^= 1
		if freshChallenge(b64(raw), now.Add(time.Second)) {
			t.Error("taken with byte", i, "changed")
		}
		raw[i] ^= 1
	}
}

func TestOnlyThisComputerStandsInForGoogle(t *testing.T) {
	for address, want := range map[string]bool{
		"http://127.0.0.1:5/certs": true, "http://[::1]:5/certs": true,
		"http://192.0.2.1/certs": false, "https://example.com/certs": false, "http://127.0.0.1@example.com/": false,
		"http://127.0.0.1.example.com/": false, "http://localhost/": false, "http://0.0.0.0/": false, "": false, "://": false,
	} {
		k := &keySet{url: "as it was"}
		if err := k.takeKeysFrom(address); (err == nil) != want || (k.url == address) != want {
			t.Errorf("%q: %v, now %q", address, err, k.url)
		}
	}
}

// Someone who hangs up while the keys are fetched must not cost the owner the sign-in.
func TestAHangUpDoesNotStopTheFetch(t *testing.T) {
	arrived, gone := make(chan bool, 9), make(chan bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived <- true
		<-gone
		_, _ = w.Write([]byte(`{"keys":[{"kid":"k","kty":"RSA","alg":"RS256","use":"sig","n":"AQAB","e":"AQAB"}]}`))
	}))
	defer srv.Close()
	k := &keySet{url: srv.URL, client: srv.Client(), now: time.Now}
	stranger, hangUp := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- k.ready(stranger) }()
	<-arrived
	hangUp()
	time.Sleep(50 * time.Millisecond)
	close(gone)
	<-done
	if err := k.ready(t.Context()); err != nil {
		t.Error("the owner gets:", err)
	}
}

// The wait before another try runs from the end of the last one, or a slow failure has none.
func TestASlowOutageIsAskedOnce(t *testing.T) {
	var clock, asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		clock.Add(int64(10 * time.Second)) // how long this answer took
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	start := time.Now()
	k := &keySet{url: srv.URL, client: srv.Client(), now: func() time.Time { return start.Add(time.Duration(clock.Load())) }}
	for range 4 {
		if k.ready(t.Context()) == nil {
			t.Error("ready without a key")
		}
	}
	if asked.Load() != 1 {
		t.Error("asked", asked.Load(), "times")
	}
}

func TestTokenCommandLeavesADamagedListAlone(t *testing.T) {
	w := newV1World(t)
	path := w.s.cfg.deviceFile()
	if tokenCommand(w.s.cfg, []string{"revoke", "nobody"}) != 1 {
		t.Error("revoking an id that is not there is no failure")
	}
	const torn = `{"devices":[{"id":"a"`
	w.write("config/devices.json", torn, 0o600)
	if path != filepath.Join(w.root, "config/devices.json") {
		t.Fatal("the list is somewhere else:", path)
	}
	for _, args := range [][]string{{"new", "x"}, {"revoke", "a"}} {
		if tokenCommand(w.s.cfg, args) == 0 {
			t.Error(args, "says it worked")
		}
	}
	if b, _ := os.ReadFile(path); string(b) != torn {
		t.Error("overwritten with", string(b))
	}
}

// Only a plain answer with a usable RSA key in it replaces the keys at hand.
func TestWhatCountsAsKeysFromGoogle(t *testing.T) {
	const good = `{"kid":"k","kty":"RSA","alg":"RS256","use":"sig","n":"AQAB","e":"AQAB"}`
	for name, x := range map[string]struct {
		code int
		body string
		want bool
	}{
		"a key":             {200, `{"keys":[` + good + `]}`, true},
		"one among others":  {200, `{"keys":[{"kid":"e","kty":"EC","alg":"ES256","use":"sig"},` + good + `]}`, true},
		"an error with one": {500, `{"keys":[` + good + `]}`, false},
		"a redirect":        {302, `{"keys":[` + good + `]}`, false},
		"a page":            {200, "<html>", false},
		"none":              {200, `{"keys":[]}`, false},
		"for encryption":    {200, `{"keys":[` + strings.Replace(good, "sig", "enc", 1) + `]}`, false},
		"another algorithm": {200, `{"keys":[` + strings.Replace(good, "RS256", "RS1", 1) + `]}`, false},
		"another kind":      {200, `{"keys":[` + strings.Replace(good, `"RSA"`, `"EC"`, 1) + `]}`, false},
		"too long":          {200, `{"x":"` + strings.Repeat("x", 65<<10) + `","keys":[` + good + `]}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/certs" { // where the redirect goes
				_, _ = w.Write([]byte(`{"keys":[` + good + `]}`))
				return
			}
			w.Header().Set("Location", "/elsewhere")
			w.WriteHeader(x.code)
			_, _ = w.Write([]byte(x.body))
		}))
		k := &keySet{url: srv.URL + "/certs", client: pairing.keys.client, now: time.Now}
		if err := k.ready(t.Context()); (err == nil) != x.want {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
	}
}

// slowGoogle has given one key, and then does not answer until done is called.
func slowGoogle(t *testing.T, key string) (k *keySet, asked chan bool, done func()) {
	asked, hang := make(chan bool, 9), make(chan bool)
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if first.Swap(true) {
			asked <- true
			<-hang
		}
		_, _ = w.Write([]byte(key))
	}))
	k = &keySet{url: srv.URL, client: srv.Client(), now: time.Now}
	if err := k.ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	k.now = func() time.Time { return time.Now().Add(2 * time.Minute) } // so an unknown key is looked up again
	done = sync.OnceFunc(func() { close(hang) })
	t.Cleanup(func() { done(); srv.Close() })
	return k, asked, done
}

// A made-up key id has the keys fetched again. That must not hold up a sign-in whose key is there.
func TestAForgeryDoesNotHoldUpTheOwner(t *testing.T) {
	k, asked, done := slowGoogle(t, `{"keys":[{"kid":"real","kty":"RSA","alg":"RS256","use":"sig","n":"AQAB","e":"AQAB"}]}`)
	forged, owner := make(chan error, 1), make(chan error, 1)
	go func() { _, err := k.key(t.Context(), "forged"); forged <- err }()
	select {
	case <-asked:
	case err := <-forged:
		t.Fatal("the keys were not asked for:", err)
	}
	go func() {
		_, err := k.key(t.Context(), "real")
		owner <- errors.Join(err, k.ready(t.Context()))
	}()
	select {
	case err := <-owner:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the owner waits for the forgery")
	}
	done()
	if err := <-forged; !errors.Is(err, errNoKey) {
		t.Error("the forgery gets:", err)
	}
}

// The settings count at the moment a phone is let in, not only when its sign-in began.
func TestASignInUnderWayDoesNotOutliveItsSettings(t *testing.T) {
	for name, then := range map[string]string{
		"another owner": `{"web_client":"web","android_client":"app","email":"new@gmail.com","home":["127.0.0.0/24"]}`,
		"turned off":    `{"email":"owner@gmail.com"}`,
		"another home":  `{"web_client":"web","android_client":"app","email":"owner@gmail.com","home":["10.1.2.0/24"]}`,
		"another app":   `{"web_client":"web","android_client":"app2","email":"owner@gmail.com","home":["127.0.0.0/24"]}`,
	} {
		w, g := newV1World(t), fakeGoogle(t)
		mac := w.certified()
		w.googleOn("127.0.0.0/24")
		tok := fresh()
		ch := w.challenge(tok)
		id := g.sign(map[string]any{"nonce": pairingNonce(mac, ch, tok)})
		given := pairing.keys
		arrived, hang := make(chan bool, 9), make(chan bool)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			arrived <- true
			<-hang
			http.Redirect(w, r, given.url, http.StatusFound)
		}))
		pairing.keys = &keySet{url: srv.URL, client: http.DefaultClient, now: time.Now} // which follows it
		code := make(chan int)
		go func() { code <- w.pair(tok, ch, id) }()
		select {
		case <-arrived:
		case c := <-code:
			t.Fatal(name, ": the keys were not asked for:", c)
		}
		w.write("config/google.json", then, 0o600)
		close(hang)
		if c := <-code; c != 403 || w.st(tok) != 401 {
			t.Errorf("%s: %d, want 403", name, c)
		}
		if f, _ := readDevices(w.s.cfg.deviceFile()); f.Owner != "" {
			t.Errorf("%s: the old account is the owner", name)
		}
		pairing.keys = given
		srv.Close()
	}
}

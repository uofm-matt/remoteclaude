package main

import (
	"cmp"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	leeway     = 2 * time.Minute
	maxIDToken = 8 << 10
)

var (
	errNoKeys = errors.New("no keys from Google")
	errNoKey  = errors.New("signed with a key Google does not have")
	errClock  = errors.New("not valid at this computer's time")
)

type claims struct {
	Iss   string `json:"iss"`
	Aud   string `json:"aud"`
	Azp   string `json:"azp"`
	Sub   string `json:"sub"`
	Nonce string `json:"nonce"`
	Email string `json:"email"`
	// a bool, or a string in some answers of Google's
	Verified any   `json:"email_verified"`
	Iat      int64 `json:"iat"`
	Exp      int64 `json:"exp"`
}

type keySet struct {
	url    string
	client *http.Client // has a timeout and follows no redirect
	now    func() time.Time

	mu      sync.Mutex // for the next two, and never held while Google is asked
	keys    map[string]*rsa.PublicKey
	expires time.Time

	asking  sync.Mutex // one fetch at a time, and for the next two
	fetched time.Time  // the last try, also one that failed
	failed  error      // how it failed
}

// takeKeysFrom is for the contract suite, which signs with a key of its own. Only this computer can
// stand in for Google.
func (s *keySet) takeKeysFrom(address string) error {
	u, err := url.Parse(address)
	if err != nil {
		return err
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err != nil || !ip.IsLoopback() {
		return errors.New("not a loopback address")
	}
	s.url = address
	return nil
}

// cached is the key that is at hand, or nil, and whether there are any.
func (s *keySet) cached(kid string) (k *rsa.PublicKey, have bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.now().Before(s.expires) {
		return nil, false
	}
	return s.keys[kid], true
}

func (s *keySet) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	if k, _ := s.cached(kid); k != nil { // without waiting for a fetch that someone else caused
		return k, nil
	}
	s.asking.Lock()
	defer s.asking.Unlock()
	k, have := s.cached(kid)
	if k != nil {
		return k, nil
	}
	// an unknown kid may be a new key, but a made-up one must not cause a fetch per request
	now, wait := s.now(), 10*time.Second
	if have {
		wait = time.Minute
	}
	if now.Sub(s.fetched) < wait {
		return nil, cmp.Or(s.failed, errNoKey)
	}
	// the keys are for everyone, so a caller who hangs up does not stop it
	keys, age, err := s.fetch(context.WithoutCancel(ctx))
	s.fetched = s.now()
	if err != nil {
		s.failed = fmt.Errorf("%w: %w", errNoKeys, err)
		return nil, s.failed
	}
	s.failed = nil
	s.mu.Lock()
	s.keys, s.expires = keys, now.Add(age)
	s.mu.Unlock()
	if k = keys[kid]; k == nil {
		return nil, errNoKey
	}
	return k, nil
}

// ready is an error when there are no keys and none can be fetched.
func (s *keySet) ready(ctx context.Context) error {
	if _, have := s.cached(""); have {
		return nil
	}
	if _, err := s.key(ctx, ""); errors.Is(err, errNoKeys) {
		return err
	}
	return nil
}

func (s *keySet) fetch(ctx context.Context) (map[string]*rsa.PublicKey, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("key set: %s", resp.Status)
	}
	var set struct {
		Keys []struct{ Kid, Kty, Alg, Use, N, E string }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&set); err != nil {
		return nil, 0, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if k.Kty != "RSA" || k.Alg != "RS256" || k.Use != "sig" || errN != nil || errE != nil || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, 0, errors.New("key set: no usable key")
	}
	return keys, maxAge(resp.Header), nil
}

// maxAge is what Cache-Control still allows, between a minute and a day.
func maxAge(h http.Header) time.Duration {
	age := time.Hour
	for part := range strings.SplitSeq(h.Get("Cache-Control"), ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(part), "max-age="); ok {
			if n, err := strconv.Atoi(v); err == nil {
				spent, _ := strconv.Atoi(h.Get("Age"))
				age = time.Duration(n-spent) * time.Second
			}
		}
	}
	return min(max(age, time.Minute), 24*time.Hour)
}

// verify returns who signed in. The caller decides whether that is the owner.
func (s *keySet) verify(ctx context.Context, token string, from []client, nonce string) (claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims{}, errors.New("not a JWT")
	}
	var header struct{ Alg, Kid string }
	if err := decode(parts[0], &header); err != nil {
		return claims{}, err
	}
	if header.Alg != "RS256" { // never let the token pick the algorithm
		return claims{}, errors.New("not RS256")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return claims{}, err
	}
	key, err := s.key(ctx, header.Kid)
	if err != nil {
		return claims{}, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return claims{}, err
	}
	var c claims
	if err := decode(parts[1], &c); err != nil {
		return claims{}, err
	}
	now := s.now()
	switch {
	case c.Iss != "https://accounts.google.com" && c.Iss != "accounts.google.com":
		return claims{}, errors.New("wrong issuer")
	case !slices.Contains(from, client{c.Aud, c.Azp}): // as a pair, or two halves would do
		return claims{}, errors.New("not one of our clients")
	case c.Sub == "":
		return claims{}, errors.New("no person")
	case nonce == "" || subtle.ConstantTimeCompare([]byte(c.Nonce), []byte(nonce)) != 1:
		return claims{}, errors.New("wrong nonce")
	case !now.Before(time.Unix(c.Exp, 0).Add(leeway)):
		return claims{}, errClock
	case now.Add(leeway).Before(time.Unix(c.Iat, 0)):
		return claims{}, errClock
	}
	return c, nil
}

func decode(part string, into any) error {
	b, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

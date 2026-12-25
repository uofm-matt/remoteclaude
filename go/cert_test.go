package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var serverAuth = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// verify says whether a client that trusts only dir's CA accepts the certificate for host.
func verify(t *testing.T, dir string, cert *x509.Certificate, host string, at time.Time) error {
	t.Helper()
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(read(t, filepath.Join(dir, "ca.pem"))) {
		t.Fatal("ca.pem holds no certificate")
	}
	_, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: host, CurrentTime: at})
	return err
}

func leaf(t *testing.T, dir string) *x509.Certificate {
	t.Helper()
	f := filepath.Join(dir, "server.pem")
	pair, err := tls.LoadX509KeyPair(f, f)
	if err != nil {
		t.Fatal(err)
	}
	return pair.Leaf
}

func TestCertsCoverTheirHostsAndNoOthers(t *testing.T) {
	dir, now := filepath.Join(t.TempDir(), "tls"), time.Now()
	if _, made, err := makeCerts(dir, []string{"10.0.0.5", "box.local"}, now); err != nil || !made {
		t.Fatal(made, err)
	}
	cert := leaf(t, dir)
	ca, err := tls.LoadX509KeyPair(filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*x509.Certificate{ca.Leaf, cert} {
		if key, ok := c.PublicKey.(*ecdsa.PublicKey); !ok || key.Curve != elliptic.P384() || c.SignatureAlgorithm != x509.ECDSAWithSHA384 {
			t.Error(c.Subject, "is not P-384 with SHA-384")
		}
	}
	for _, host := range []string{"10.0.0.5", "box.local", "127.0.0.1", "localhost"} {
		if err := verify(t, dir, cert, host, now); err != nil {
			t.Error(host, err)
		}
	}
	for _, host := range []string{"10.0.0.6", "other.local", "example.com"} {
		if verify(t, dir, cert, host, now) == nil {
			t.Error(host, "accepted")
		}
	}
	if cert.NotAfter.Sub(cert.NotBefore) > 825*24*time.Hour || !slices.Equal(cert.ExtKeyUsage, serverAuth) {
		t.Error("Apple refuses it:", cert.NotBefore, cert.NotAfter, cert.ExtKeyUsage)
	}
	if !ca.Leaf.PermittedDNSDomainsCritical || !ca.Leaf.MaxPathLenZero || !slices.Equal(ca.Leaf.ExtKeyUsage, serverAuth) {
		t.Error("the CA is not limited to signing TLS servers for its hosts")
	}
	for _, name := range []string{"ca.key", "server.pem", "ca.pem"} {
		if fi, err := os.Stat(filepath.Join(dir, name)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Error(name, fi.Mode(), err)
		}
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Error(fi.Mode())
	}
	if bytes.Contains(read(t, filepath.Join(dir, "ca.pem")), []byte("PRIVATE")) {
		t.Error("the file for clients holds a key")
	}
}

// The CA key can still sign anything, so what limits it is the client: a certificate for
// another site must fail to verify even though the CA signed it.
func TestTheCACannotVouchForAnotherSite(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	if _, _, err := makeCerts(dir, []string{"10.0.0.5"}, now); err != nil {
		t.Fatal(err)
	}
	ca, err := tls.LoadX509KeyPair(filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"example.com", "10.0.0.6", "::1"} {
		if _, _, err := newServerCert(ca.Leaf, ca.PrivateKey, []string{host}, now); err == nil {
			t.Error(host, "accepted")
		}
	}
}

func TestARenewalKeepsTheCAAndAFailedOneChangesNothing(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	if _, _, err := makeCerts(dir, []string{"10.0.0.5"}, now); err != nil {
		t.Fatal(err)
	}
	ca, first := read(t, filepath.Join(dir, "ca.pem")), read(t, filepath.Join(dir, "server.pem"))
	later := now.Add(700 * 24 * time.Hour)
	if _, made, err := makeCerts(dir, []string{"10.0.0.5"}, later); err != nil || made {
		t.Fatal(made, err)
	}
	second := read(t, filepath.Join(dir, "server.pem"))
	if !bytes.Equal(ca, read(t, filepath.Join(dir, "ca.pem"))) || bytes.Equal(first, second) {
		t.Error("a renewal must keep the CA and replace the server certificate")
	}
	if err := verify(t, dir, leaf(t, dir), "10.0.0.5", now.Add(1400*24*time.Hour)); err != nil {
		t.Error(err)
	}
	if _, _, err := makeCerts(dir, []string{"10.0.0.6"}, later); err == nil {
		t.Error("a host the CA does not cover was accepted")
	}
	if !bytes.Equal(second, read(t, filepath.Join(dir, "server.pem"))) {
		t.Error("a refused host replaced the server certificate")
	}
}

// Go's own check of a certificate accepts a "name" that is no host name when the certificate
// holds the same text, so these have to be refused before one is made.
func TestAHostThatIsNoHostIsRefusedAndLeavesNothingBehind(t *testing.T) {
	dir, now := filepath.Join(t.TempDir(), "tls"), time.Now()
	for _, h := range []string{
		"https://10.0.0.5", "10.0.0.5:8788", "10.0.0.5/24", "10.0.5", "10.0.0.5,box.local", "[::1]", "fe80::1%en0",
		"box.local.", ".local", "a..b", "*.local", "a b.local", "-a.local", "box_1.local", "",
		"local", "box", // one label: as a limit it would cover every name under it
	} {
		if _, _, err := makeCerts(dir, []string{"10.0.0.5", h}, now); err == nil {
			t.Errorf("%q accepted", h)
		}
		if _, err := os.Stat(dir); err == nil {
			t.Fatalf("%q left files behind", h)
		}
	}
	if _, _, err := makeCerts(dir, []string{"10.0.0.5", "fd00::5", "Box-1.Local"}, now); err != nil {
		t.Error(err)
	}
}

func TestACACertificateIsNeverLeftWithoutItsKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "ca.key"), 0o700); err != nil { // so writing the key fails
		t.Fatal(err)
	}
	if _, _, err := makeCerts(dir, []string{"10.0.0.5"}, time.Now()); err == nil {
		t.Fatal("no error")
	}
	if _, err := os.Stat(filepath.Join(dir, "ca.pem")); err == nil {
		t.Error("ca.pem was written")
	}
}

func TestAServerCertificateEndsWithItsCA(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	if _, _, err := makeCerts(dir, []string{"10.0.0.5"}, now); err != nil {
		t.Fatal(err)
	}
	cert, _, err := makeCerts(dir, []string{"10.0.0.5"}, now.Add(caLife-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if cert.NotAfter.After(now.Add(caLife)) {
		t.Error("outlives its CA:", cert.NotAfter)
	}
}

func TestOnlyAHostTheCADoesNotCoverSaysToStartAgain(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	if _, _, err := makeCerts(dir, []string{"10.0.0.5"}, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := makeCerts(dir, []string{"10.0.0.6"}, now); err == nil || !strings.Contains(err.Error(), "new CA") {
		t.Error(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.key"), []byte("torn"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := makeCerts(dir, []string{"10.0.0.5"}, now); err == nil || strings.Contains(err.Error(), "new CA") {
		t.Error(err)
	}
}

// A resumed session would skip the certificate, so a client could go on under a replaced one.
func TestNoConnectionResumesAnEarlierOne(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := makeCerts(dir, []string{"10.0.0.5"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", (&Config{TLSDir: dir}).tlsConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() { _ = http.Serve(ln, http.NotFoundHandler()) }()
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(read(t, filepath.Join(dir, "ca.pem")))
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{RootCAs: roots, ClientSessionCache: tls.NewLRUClientSessionCache(4)},
	}}
	for i := range 3 {
		res, err := client.Get("https://" + ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body) // a ticket arrives with the answer
		_ = res.Body.Close()
		if res.TLS.DidResume {
			t.Error("connection", i, "resumed")
		}
	}
}

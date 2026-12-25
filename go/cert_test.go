package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
	if made, err := makeCerts(dir, []string{"10.0.0.5", "box.local"}, now); err != nil || !made {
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
	if verify(t, dir, cert, "10.0.0.5", now.Add(826*24*time.Hour)) == nil {
		t.Error("good for longer than Apple allows")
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
	if _, err := makeCerts(dir, []string{"10.0.0.5"}, now); err != nil {
		t.Fatal(err)
	}
	ca, err := tls.LoadX509KeyPair(filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"example.com", "10.0.0.6", "::1"} {
		if _, err := newServerCert(ca.Leaf, ca.PrivateKey, []string{host}, now); err == nil {
			t.Error(host, "accepted")
		}
	}
}

func TestARenewalKeepsTheCAAndAFailedOneChangesNothing(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	if _, err := makeCerts(dir, []string{"10.0.0.5"}, now); err != nil {
		t.Fatal(err)
	}
	ca, first := read(t, filepath.Join(dir, "ca.pem")), read(t, filepath.Join(dir, "server.pem"))
	later := now.Add(700 * 24 * time.Hour)
	if made, err := makeCerts(dir, []string{"10.0.0.5"}, later); err != nil || made {
		t.Fatal(made, err)
	}
	second := read(t, filepath.Join(dir, "server.pem"))
	if !bytes.Equal(ca, read(t, filepath.Join(dir, "ca.pem"))) || bytes.Equal(first, second) {
		t.Error("a renewal must keep the CA and replace the server certificate")
	}
	if err := verify(t, dir, leaf(t, dir), "10.0.0.5", now.Add(1400*24*time.Hour)); err != nil {
		t.Error(err)
	}
	if _, err := makeCerts(dir, []string{"10.0.0.6"}, later); err == nil {
		t.Error("a host the CA does not cover was accepted")
	}
	if !bytes.Equal(second, read(t, filepath.Join(dir, "server.pem"))) {
		t.Error("a refused host replaced the server certificate")
	}
}

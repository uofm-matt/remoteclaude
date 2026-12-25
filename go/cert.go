package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// HTTPS uses a private CA made on this computer:
//
//	rcgo cert HOST...    HOST is an address or a name clients use, such as 10.0.0.5
//
// The first run makes the CA and a server certificate. Later runs keep the CA, so the clients
// that trust it need no change, and only replace the server certificate. The running server
// reads it on every handshake, so a renewal needs no restart.
//
//	ca.pem      the CA certificate, public: clients install this one
//	ca.key      its key, which never leaves this computer
//	server.pem  the server's certificate and key in one file, so they are replaced together

const (
	caLife = 10 * 365 * 24 * time.Hour
	// Apple refuses a server certificate valid for more than 825 days, private CA or not.
	serverLife = 800 * 24 * time.Hour
	clockSkew  = time.Hour
)

func (c *Config) serverCert() string { return filepath.Join(c.TLSDir, "server.pem") }

func (c *Config) tlsConfig() *tls.Config {
	return &tls.Config{
		MinVersion:             tls.VersionTLS13,
		SessionTicketsDisabled: true, // a resumed session would skip the certificate
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return c.loadServerCert()
		},
	}
}

// loadServerCert's error is os.ErrNotExist when no certificate was ever made.
func (c *Config) loadServerCert() (*tls.Certificate, error) {
	b, err := os.ReadFile(c.serverCert()) // once, so a renewal cannot land between two reads
	if err != nil {
		return nil, err
	}
	cert, err := tls.X509KeyPair(b, b)
	return &cert, err
}

// A name of two or more labels. A single one, such as "local", would let the CA vouch for every
// name under it, and a last label that starts with a digit is a mistyped address.
var fullName = regexp.MustCompile(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func checkHosts(hosts []string) error {
	for _, h := range hosts {
		if net.ParseIP(h) == nil && h != "localhost" && !fullName.MatchString(h) {
			return fmt.Errorf("%q is not an address or a full name such as box.local", h)
		}
	}
	return nil
}

func splitHosts(hosts []string) (ips []net.IP, names []string) {
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			ips = append(ips, ip)
		} else {
			names = append(names, h)
		}
	}
	return ips, names
}

// newCA makes a CA that can vouch only for TLS servers at these hosts (and at names under the
// names), so its key is no use for posing as another site to a computer that trusts it. The
// caller includes an address and a name: a kind of host with nothing listed would be left
// unlimited.
func newCA(hosts []string, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	ips, names := splitHosts(hosts)
	t := &x509.Certificate{
		Subject:                     pkix.Name{CommonName: "rc-launcher private CA"},
		NotBefore:                   now.Add(-clockSkew),
		NotAfter:                    now.Add(caLife),
		KeyUsage:                    x509.KeyUsageCertSign,
		ExtKeyUsage:                 []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid:       true,
		IsCA:                        true,
		MaxPathLenZero:              true,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         names,
	}
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		bits := len(ip) * 8
		t.PermittedIPRanges = append(t.PermittedIPRanges, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	cert, err := signed(t, t, &key.PublicKey, key)
	return cert, key, err
}

func signed(t, parent *x509.Certificate, pub, parentKey any) (*x509.Certificate, error) {
	der, err := x509.CreateCertificate(rand.Reader, t, parent, pub, parentKey)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// newServerCert returns a certificate for hosts, which ends no later than its CA, and its key.
func newServerCert(ca *x509.Certificate, caKey any, hosts []string, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, error) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	end := now.Add(serverLife)
	if ca.NotAfter.Before(end) {
		end = ca.NotAfter
	}
	ips, names := splitHosts(hosts)
	t := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "rc-launcher"},
		NotBefore:             now.Add(-clockSkew),
		NotAfter:              end,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           ips,
		DNSNames:              names,
	}
	cert, err := signed(t, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	for _, h := range hosts {
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: h, CurrentTime: now}); err != nil {
			return nil, nil, fmt.Errorf("%w\nThe CA does not cover %s. A CA only covers the hosts it was made with, so this needs a new CA: delete its folder, run this again with every host, and install the new ca.pem on every client", err, h)
		}
	}
	return cert, key, nil
}

func certToPEM(cert *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})
}

func keyToPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), err
}

type certFile struct {
	name string
	data []byte
}

// makeCerts makes the CA if there is none, then a server certificate for hosts. It writes
// nothing until both exist, so a refused run changes nothing.
func makeCerts(dir string, hosts []string, now time.Time) (cert *x509.Certificate, madeCA bool, err error) {
	if err := checkHosts(hosts); err != nil {
		return nil, false, err
	}
	// this computer itself, and the address and name that newCA needs one of each of
	for _, h := range []string{"127.0.0.1", "localhost"} {
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	var files []certFile
	var ca *x509.Certificate
	var caKey any
	caFile, caKeyFile := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key")
	if _, err := os.Stat(caFile); errors.Is(err, os.ErrNotExist) {
		newCert, key, err := newCA(hosts, now)
		if err != nil {
			return nil, false, err
		}
		keyPEM, err := keyToPEM(key)
		if err != nil {
			return nil, false, err
		}
		// the key first: a CA certificate on disk means its key is there too
		files = []certFile{{"ca.key", keyPEM}, {"ca.pem", certToPEM(newCert)}}
		ca, caKey, madeCA = newCert, key, true
	} else {
		pair, err := tls.LoadX509KeyPair(caFile, caKeyFile)
		if err != nil {
			return nil, false, err
		}
		ca, caKey = pair.Leaf, pair.PrivateKey
	}
	cert, key, err := newServerCert(ca, caKey, hosts, now)
	if err != nil {
		return nil, false, err
	}
	keyPEM, err := keyToPEM(key)
	if err != nil {
		return nil, false, err
	}
	files = append(files, certFile{"server.pem", append(certToPEM(cert), keyPEM...)})

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	for _, f := range files {
		if err := writeAtomic(filepath.Join(dir, f.name), ".cert-", f.data); err != nil {
			return nil, false, err
		}
	}
	return cert, madeCA, nil
}

// certCommand runs `rcgo cert HOST...` and returns the exit code.
func certCommand(cfg *Config, hosts []string) int {
	if len(hosts) == 0 {
		fmt.Fprintln(os.Stderr, "usage: rcgo cert HOST...   (an address or name clients use)")
		return 2
	}
	cert, madeCA, err := makeCerts(cfg.TLSDir, hosts, time.Now())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if madeCA {
		fmt.Println("new CA, to install on clients:", filepath.Join(cfg.TLSDir, "ca.pem"))
		fmt.Println("A server that was started without a certificate needs a restart.")
	}
	fmt.Println("server certificate good until", cert.NotAfter.Format(time.DateOnly))
	return 0
}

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
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, err := tls.LoadX509KeyPair(c.serverCert(), c.serverCert())
			return &cert, err
		},
	}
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

// newCA makes a CA that can vouch for these hosts and no others, so its key is no use for
// posing as another site to a computer that trusts it. The caller includes an address and a
// name: a kind of host with nothing listed would be left unlimited.
func newCA(hosts []string, now time.Time) (certDER []byte, key *ecdsa.PrivateKey, err error) {
	key, err = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	ips, names := splitHosts(hosts)
	t := &x509.Certificate{
		Subject:                     pkix.Name{CommonName: "rc-launcher private CA"},
		NotBefore:                   now.Add(-clockSkew),
		NotAfter:                    now.Add(caLife),
		KeyUsage:                    x509.KeyUsageCertSign,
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
	certDER, err = x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	return certDER, key, err
}

// newServerCert returns the certificate and key for hosts, as one PEM file.
func newServerCert(ca *x509.Certificate, caKey any, hosts []string, now time.Time) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	ips, names := splitHosts(hosts)
	t := &x509.Certificate{
		Subject:               pkix.Name{CommonName: "rc-launcher"},
		NotBefore:             now.Add(-clockSkew),
		NotAfter:              now.Add(serverLife),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           ips,
		DNSNames:              names,
	}
	der, err := x509.CreateCertificate(rand.Reader, t, ca, &key.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	for _, h := range hosts {
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: h, CurrentTime: now}); err != nil {
			return nil, fmt.Errorf("the CA cannot vouch for %s: %w", h, err)
		}
	}
	keyPEM, err := keyToPEM(key)
	return append(certToPEM(der), keyPEM...), err
}

func certToPEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func keyToPEM(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), err
}

// makeCerts makes the CA if there is none, then a server certificate for hosts.
func makeCerts(dir string, hosts []string, now time.Time) (madeCA bool, err error) {
	// this computer itself, and the address and name that newCA needs one of each of
	for _, h := range []string{"127.0.0.1", "localhost"} {
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	caFile, caKeyFile := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "ca.key")
	if _, err := os.Stat(caFile); errors.Is(err, os.ErrNotExist) {
		der, key, err := newCA(hosts, now)
		if err != nil {
			return false, err
		}
		keyPEM, err := keyToPEM(key)
		if err != nil {
			return false, err
		}
		// the key first: a CA certificate on disk means its key is there too
		if err := writeAtomic(caKeyFile, ".ca-", keyPEM); err != nil {
			return false, err
		}
		if err := writeAtomic(caFile, ".ca-", certToPEM(der)); err != nil {
			return false, err
		}
		madeCA = true
	}
	pair, err := tls.LoadX509KeyPair(caFile, caKeyFile)
	if err != nil {
		return madeCA, err
	}
	b, err := newServerCert(pair.Leaf, pair.PrivateKey, hosts, now)
	if err != nil {
		return madeCA, err
	}
	return madeCA, writeAtomic(filepath.Join(dir, "server.pem"), ".server-", b)
}

// certCommand runs `rcgo cert HOST...` and returns the exit code.
func certCommand(cfg *Config, hosts []string) int {
	if len(hosts) == 0 || slices.ContainsFunc(hosts, func(h string) bool { return h == "" || h[0] == '-' }) {
		fmt.Fprintln(os.Stderr, "usage: rcgo cert HOST...   (an address or name clients use)")
		return 2
	}
	now := time.Now()
	madeCA, err := makeCerts(cfg.TLSDir, hosts, now)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		fmt.Fprintln(os.Stderr, "A CA only covers the hosts it was made with. For others, delete", cfg.TLSDir, "and install the new CA on every client.")
		return 1
	}
	if madeCA {
		fmt.Println("new CA, to install on clients:", filepath.Join(cfg.TLSDir, "ca.pem"))
	}
	fmt.Println("server certificate good until", now.Add(serverLife).Format(time.DateOnly))
	return 0
}

package deploy

import (
	"bytes"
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
	"time"
)

// Never serialize the key pair. Public trust is reconstructed from parsed
// certificates, not copied from operator-supplied PEM files.
type trust struct {
	ca    *x509.Certificate
	chain []*x509.Certificate
}

func certPEM(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

func (t trust) chainPEM() []byte {
	var b bytes.Buffer
	for _, c := range t.chain {
		b.Write(certPEM(c))
	}
	return b.Bytes()
}

func parseCerts(data []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	for len(bytes.TrimSpace(data)) != 0 {
		block, rest := pem.Decode(data)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 {
			return nil, errors.New("expected only PEM certificates")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("invalid X.509 certificate")
		}
		certs = append(certs, cert)
		data = rest
	}
	return certs, nil
}

func parseCA(data []byte) (*x509.Certificate, error) {
	certs, err := parseCerts(data)
	if err != nil || len(certs) != 1 || !certs[0].IsCA || !certs[0].BasicConstraintsValid {
		return nil, errors.New("ca.crt must contain one trusted CA certificate")
	}
	ca := certs[0]
	now := time.Now()
	if now.Before(ca.NotBefore) || now.After(ca.NotAfter) {
		return nil, fmt.Errorf("CA not currently valid (expires=%s); check the clock and restore valid trust", ca.NotAfter.UTC().Format(time.RFC3339))
	}
	return ca, nil
}

func verify(ca *x509.Certificate, data []byte, host string) (trust, error) {
	return verifyLeaf(ca, data, host, "server", x509.ExtKeyUsageServerAuth)
}

func verifyLeaf(ca *x509.Certificate, data []byte, host, name string, usage x509.ExtKeyUsage) (trust, error) {
	chain, err := parseCerts(data)
	if err != nil || len(chain) == 0 || chain[0].IsCA {
		return trust{}, fmt.Errorf("%s.crt must contain a leaf followed by any intermediates", name)
	}
	roots, intermediates := x509.NewCertPool(), x509.NewCertPool()
	roots.AddCert(ca)
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := chain[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, DNSName: host, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
		return trust{}, fmt.Errorf("%s certificate verification failed (expires=%s); check usage, hostname, CA chain and clock or renew", name, chain[0].NotAfter.UTC().Format(time.RFC3339))
	}
	return trust{ca, chain}, nil
}

func readCA(dir string) (*x509.Certificate, error) {
	data, err := readFile(filepath.Join(dir, "ca.crt"))
	if err != nil {
		return nil, err
	}
	return parseCA(data)
}

func readServer(dir, host string) (trust, []byte, error) {
	ca, err := readCA(dir)
	if err != nil {
		return trust{}, nil, err
	}
	return readLeaf(dir, ca, host, "server", x509.ExtKeyUsageServerAuth)
}

func readLeaf(dir string, ca *x509.Certificate, host, name string, usage x509.ExtKeyUsage) (trust, []byte, error) {
	cert, err := readFile(filepath.Join(dir, name+".crt"))
	if err != nil {
		return trust{}, nil, err
	}
	key, err := readFile(filepath.Join(dir, name+".key"))
	if err != nil {
		return trust{}, nil, err
	}
	block, rest := pem.Decode(key)
	if block == nil || len(block.Headers) != 0 || len(bytes.TrimSpace(rest)) != 0 || bytes.Count(key, []byte("-----BEGIN ")) != 1 {
		return trust{}, nil, fmt.Errorf("%s.key must contain only one private key", name)
	}
	key = pem.EncodeToMemory(block)
	if _, err := tls.X509KeyPair(cert, key); err != nil {
		return trust{}, nil, fmt.Errorf("%[1]s.key must match %[1]s.crt and be unencrypted PEM", name)
	}
	t, err := verifyLeaf(ca, cert, host, name, usage)
	return t, key, err
}

func issue(host string, ca *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "Simulsys Panel"},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(1, 0, 0),
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	if ca == nil {
		template.IsCA = true
		template.MaxPathLenZero = true
		template.Subject.CommonName = "Simulsys deployment CA"
		template.KeyUsage = x509.KeyUsageCertSign
		template.NotAfter = now.AddDate(10, 0, 0)
		ca, signer = template, key
	} else {
		if template.NotAfter.After(ca.NotAfter) {
			template.NotAfter = ca.NotAfter
		}
		template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		if ip := net.ParseIP(host); ip != nil {
			template.IPAddresses = []net.IP{ip}
		} else {
			template.DNSNames = []string{host}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, signer)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	return cert, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), err
}

func localCA(ca *x509.Certificate, key []byte) (*ecdsa.PrivateKey, error) {
	pair, err := tls.X509KeyPair(certPEM(ca), key)
	if err != nil {
		return nil, errors.New("local CA key mismatch; restore the original CA key")
	}
	signer, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("invalid local CA key")
	}
	return signer, nil
}

// Renewals reference the original private CA without copying it into every
// generation. Imported deployments must supply a replacement chain and key.
func (o options) installTLS(c config, previous *x509.Certificate) (trust, error) {
	host := c["SIMULSYS_TLS_SERVER_NAME"]
	var t trust
	var key, caKey []byte
	var err error
	if o.importDir != "" {
		t, key, err = readServer(o.importDir, host)
		if err != nil {
			return trust{}, err
		}
		if previous != nil && !previous.Equal(t.ca) {
			return trust{}, errors.New("renewal must preserve the CA trusted by existing nodes")
		}
	} else {
		ca := previous
		if ca == nil {
			ca, caKey, err = issue("", nil, nil)
		} else if c["SIMULSYS_CA_DIR"] != "" {
			caKey, err = readFile(filepath.Join(o.dir, c["SIMULSYS_CA_DIR"], "ca.key"))
		} else {
			return trust{}, errors.New("renew imported certificates with --import-dir")
		}
		if err != nil {
			return trust{}, err
		}
		signer, err := localCA(ca, caKey)
		if err != nil {
			return trust{}, err
		}
		leaf, leafKey, err := issue(host, ca, signer)
		if err != nil {
			return trust{}, err
		}
		t, key = trust{ca, []*x509.Certificate{leaf}}, leafKey
	}
	dir, err := storeCA(o.dir, t.ca)
	if err != nil {
		return trust{}, err
	}
	if previous == nil && caKey != nil {
		private, err := os.MkdirTemp(o.dir, "ca-")
		if err != nil {
			return trust{}, err
		}
		if err := os.WriteFile(filepath.Join(private, "ca.key"), caKey, 0600); err != nil {
			return trust{}, err
		}
		c["SIMULSYS_CA_DIR"] = filepath.Base(private)
	}
	if err := serviceFile(dir, "server.crt", t.chainPEM()); err != nil {
		return trust{}, err
	}
	if err := serviceFile(dir, "server.key", key); err != nil {
		return trust{}, err
	}
	c["SIMULSYS_TLS_DIR"] = filepath.Base(dir)
	c["SIMULSYS_CA_SHA256"] = fingerprint(t.ca)
	return t, nil
}

// Each unpublished generation is private (0700). Only the individual server
// files and public CA are bind-mounted into containers with different UIDs.
func storeCA(parent string, ca *x509.Certificate) (string, error) {
	dir, err := os.MkdirTemp(parent, "tls-")
	if err != nil {
		return "", err
	}
	if err := serviceFile(dir, "ca.crt", certPEM(ca)); err != nil {
		return "", err
	}
	return dir, nil
}

func serviceFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	return os.Chmod(path, 0444) // override a restrictive installer umask
}

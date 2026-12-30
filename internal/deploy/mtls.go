package deploy

import (
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

var clientGeneration = regexp.MustCompile(`^mtls-[0-9]+$`)

// Read only public trust on a Panel. A Judge Node also needs its own leaf
// and matching private key, never the authority that signed it.
func readClient(dir, role string) (trust, []byte, error) {
	data, err := readFile(filepath.Join(dir, "client-ca.crt"))
	if err != nil {
		return trust{}, nil, err
	}
	ca, err := parseCA(data)
	if err != nil || role == "panel" {
		return trust{ca: ca}, nil, err
	}
	return readLeaf(dir, ca, "", "client", x509.ExtKeyUsageClientAuth)
}

func (o options) clientIdentity(c config, cmd string) (trust, []byte, error) {
	role, dir := c["SIMULSYS_ROLE"], c["SIMULSYS_MTLS_DIR"]
	if cmd == "mtls" {
		if o.mtlsDir == "" {
			return trust{}, nil, errors.New("mtls requires --mtls-dir")
		}
		return readClient(o.mtlsDir, role)
	}
	if dir == "" {
		if o.mtlsDir == "" {
			return trust{}, nil, nil
		}
		if c["SIMULSYS_REMOTE"] == "true" {
			return trust{}, nil, errors.New("use mtls to enable client authentication on an existing remote deployment")
		}
		return readClient(o.mtlsDir, role)
	}
	if !clientGeneration.MatchString(dir) {
		return trust{}, nil, errors.New("invalid mTLS directory; restore the matching configuration")
	}
	t, key, err := readClient(filepath.Join(o.dir, dir), role)
	if err != nil {
		return trust{}, nil, err
	}
	if fingerprint(t.ca) != c["SIMULSYS_CLIENT_CA_SHA256"] || len(t.chain) > 0 && fingerprint(t.chain[0]) != c["SIMULSYS_CLIENT_SHA256"] {
		return trust{}, nil, errors.New("mTLS identity mismatch; restore the original files")
	}
	if o.mtlsDir != "" {
		provided, _, err := readClient(o.mtlsDir, role)
		if err != nil || !t.ca.Equal(provided.ca) || len(t.chain) > 0 && !t.chain[0].Equal(provided.chain[0]) {
			return trust{}, nil, errors.New("use mtls to replace the installed client identity")
		}
	}
	return t, key, nil
}

func (o options) installClient(c config, t trust, key []byte) error {
	dir, err := os.MkdirTemp(o.dir, "mtls-")
	if err != nil {
		return err
	}
	if err := serviceFile(dir, "client-ca.crt", certPEM(t.ca)); err != nil {
		return err
	}
	if len(t.chain) > 0 {
		if err := serviceFile(dir, "client.crt", t.chainPEM()); err != nil {
			return err
		}
		if err := serviceFile(dir, "client.key", key); err != nil {
			return err
		}
		c["SIMULSYS_CLIENT_SHA256"] = fingerprint(t.chain[0])
	}
	c["SIMULSYS_MTLS_DIR"] = filepath.Base(dir)
	c["SIMULSYS_CLIENT_CA_SHA256"] = fingerprint(t.ca)
	return nil
}

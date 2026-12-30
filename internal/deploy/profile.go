package deploy

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

type profile struct {
	Version string `json:"version"`
	Control string `json:"controlAddress"`
	Data    string `json:"dataURL"`
	CA      string `json:"caPEM"`
	Server  string `json:"serverPEM"`
}

func fingerprint(ca *x509.Certificate) string {
	return fmt.Sprintf("%x", sha256.Sum256(ca.Raw))
}

func exportProfile(dir string, c config, t trust) error {
	if len(t.chain) == 0 {
		return errors.New("enable remote access on Panel before exporting a Node Connection Profile")
	}
	data, err := json.MarshalIndent(profile{
		Version: c["SIMULSYS_VERSION"],
		Control: net.JoinHostPort(c["SIMULSYS_TLS_SERVER_NAME"], c["SIMULSYS_CONTROL_PORT"]),
		Data:    c["INTERNAL_DATA_BASE_URL"],
		CA:      string(certPEM(t.ca)), Server: string(t.chainPEM()),
	}, "", "  ")
	if err != nil {
		return err
	}
	return publish(dir, "node-profile.json", append(data, '\n'))
}

func endpoint(address string) (string, string, error) {
	host, port, err := net.SplitHostPort(address)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || !validHost(host) || portErr != nil || n == 0 || address != net.JoinHostPort(host, strconv.FormatUint(n, 10)) {
		return "", "", errors.New("invalid profile address; re-export the profile from Panel")
	}
	return host, port, nil
}

// Authenticate both advertised names against the public chain before accepting
// a token. Persist only the CA so existing nodes survive leaf renewal. The
// profile itself must be obtained through a trusted channel.
func (o options) importProfile(c config, stdin io.Reader) error {
	if o.profile == "" {
		return errors.New("new nodes require a trusted --profile and an Enrollment Token on stdin")
	}
	data, err := readFile(o.profile)
	if err != nil {
		return err
	}
	var p profile
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil || dec.Decode(new(any)) != io.EOF || p.Version != c["SIMULSYS_VERSION"] {
		return errors.New("invalid or incompatible Node Connection Profile; use a matching release")
	}
	host, control, err := endpoint(p.Control)
	if err != nil {
		return err
	}
	address, https := strings.CutPrefix(p.Data, "https://")
	dataHost, port, err := endpoint(address)
	if !https || err != nil || dataHost != host || control == port {
		return errors.New("profile requires distinct gRPC and HTTPS endpoints on the same trusted host")
	}
	ca, err := parseCA([]byte(p.CA))
	if err != nil {
		return err
	}
	if _, err = verify(ca, []byte(p.Server), host); err != nil {
		return err
	}
	if c["SIMULSYS_TLS_DIR"] != "" {
		if c["SIMULSYS_PANEL_ADDR"] != p.Control || c["INTERNAL_DATA_BASE_URL"] != p.Data || c["SIMULSYS_CA_SHA256"] != fingerprint(ca) {
			return errors.New("profile conflicts with this node's Panel identity; use the original configuration")
		}
		return nil
	}
	token, err := enrollmentToken(stdin)
	if err != nil {
		return err
	}
	dir, err := storeCA(o.dir, ca)
	if err != nil {
		return err
	}
	c["SIMULSYS_REMOTE"] = "true"
	c["SIMULSYS_PANEL_ADDR"] = p.Control
	c["SIMULSYS_TLS_SERVER_NAME"] = host
	c["SIMULSYS_CONTROL_PORT"] = control
	c["SIMULSYS_DATA_PORT"] = port
	c["INTERNAL_DATA_BASE_URL"] = p.Data
	c["SIMULSYS_ENROLLMENT_TOKEN"] = token
	c["SIMULSYS_TLS_DIR"] = filepath.Base(dir)
	c["SIMULSYS_CA_SHA256"] = fingerprint(ca)
	return nil
}

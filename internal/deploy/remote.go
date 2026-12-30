package deploy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	dnsLabel   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	generation = regexp.MustCompile(`^tls-[0-9]+$`)
	authority  = regexp.MustCompile(`^ca-[0-9]+$`)
)

func privateIP(s string) bool {
	addr, err := netip.ParseAddr(s)
	return err == nil && addr.IsPrivate() && addr.Zone() == "" && !addr.Is4In6()
}

func validHost(s string) bool {
	if privateIP(s) {
		return true
	}
	if len(s) > 253 || strings.EqualFold(s, "localhost") || strings.HasSuffix(strings.ToLower(s), ".localhost") || strings.Trim(s, "0123456789.") == "" {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func (o options) enable(c config) error {
	if !privateIP(o.bind) {
		return errors.New("--bind must be an explicit private IP on this host")
	}
	if o.host == "" {
		o.host = o.bind
	}
	if !validHost(o.host) || privateIP(o.host) && o.host != o.bind {
		return errors.New("--host must be the bound IP or a DNS name resolving to it")
	}
	if o.control < 1 || o.control > 65535 || o.data < 1 || o.data > 65535 || o.control == o.data {
		return errors.New("control and data ports must be distinct numbers in 1–65535")
	}
	if c["SIMULSYS_REMOTE"] == "true" {
		if c["SIMULSYS_REMOTE_BIND"] != o.bind || c["SIMULSYS_TLS_SERVER_NAME"] != o.host || c["SIMULSYS_CONTROL_PORT"] != strconv.Itoa(o.control) || c["SIMULSYS_DATA_PORT"] != strconv.Itoa(o.data) {
			return errors.New("remote settings conflict; restore the matching configuration or use renew for a replacement certificate")
		}
		return nil
	}
	c["SIMULSYS_REMOTE"] = "true"
	c["SIMULSYS_REMOTE_BIND"] = o.bind
	c["SIMULSYS_TLS_SERVER_NAME"] = o.host
	c["SIMULSYS_CONTROL_PORT"] = strconv.Itoa(o.control)
	c["SIMULSYS_DATA_PORT"] = strconv.Itoa(o.data)
	c["INTERNAL_DATA_BASE_URL"] = "https://" + net.JoinHostPort(o.host, strconv.Itoa(o.data))
	return nil
}

func (o options) certificate(cmd string, c config) (trust, error) {
	if o.bind != "" || cmd == "remote" {
		if err := o.enable(c); err != nil {
			return trust{}, err
		}
	}
	if c["SIMULSYS_REMOTE"] != "true" {
		if cmd == "renew" {
			return trust{}, errors.New("enable remote access before renewing certificates")
		}
		return trust{}, nil
	}
	tlsDir := c["SIMULSYS_TLS_DIR"]
	if tlsDir == "" && o.bind != "" {
		return o.installTLS(c, nil)
	}
	if !generation.MatchString(tlsDir) || c["SIMULSYS_CA_DIR"] != "" && !authority.MatchString(c["SIMULSYS_CA_DIR"]) {
		return trust{}, errors.New("invalid TLS configuration; restore the original directory")
	}
	dir := filepath.Join(o.dir, tlsDir)
	if cmd == "renew" || c["SIMULSYS_ROLE"] == "node" {
		// A still-valid CA can renew an expired server certificate.
		ca, err := readCA(dir)
		if err != nil {
			return trust{}, err
		}
		if c["SIMULSYS_CA_SHA256"] != fingerprint(ca) {
			return trust{}, errors.New("CA mismatch; restore the original trusted certificate")
		}
		if c["SIMULSYS_ROLE"] == "node" {
			return trust{ca: ca}, nil
		}
		return o.installTLS(c, ca)
	}
	t, _, err := readServer(dir, c["SIMULSYS_TLS_SERVER_NAME"])
	if err != nil {
		return trust{}, fmt.Errorf("check TLS configuration or restore matching files: %w", err)
	}
	if c["SIMULSYS_CA_SHA256"] != fingerprint(t.ca) {
		return trust{}, errors.New("CA mismatch; restore the original trusted certificate")
	}
	if caDir := c["SIMULSYS_CA_DIR"]; caDir != "" {
		key, err := readFile(filepath.Join(o.dir, caDir, "ca.key"))
		if err != nil {
			return trust{}, fmt.Errorf("restore the original local CA key: %w", err)
		}
		if _, err := localCA(t.ca, key); err != nil {
			return trust{}, err
		}
	}
	if o.importDir != "" {
		provided, _, err := readServer(o.importDir, c["SIMULSYS_TLS_SERVER_NAME"])
		if err != nil || !provided.ca.Equal(t.ca) || !provided.chain[0].Equal(t.chain[0]) {
			return trust{}, errors.New("import does not match the installed certificate; use renew to rotate the leaf")
		}
	}
	return t, nil
}

package config

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
)

var (
	// ErrControlTLSRequired is returned when Panel starts without TLS and without local_insecure_transport.
	ErrControlTLSRequired = errors.New("control plane TLS is required unless local_insecure_transport is enabled for local loopback/UDS/private-network deployment")
	// ErrInsecurePublicControlAddr is returned when local_insecure_transport is enabled on a wildcard, LAN, or public listen address.
	ErrInsecurePublicControlAddr = errors.New("local_insecure_transport is forbidden on wildcard, LAN, or public listen addresses")
)

// BuildControlTransport validates Panel control-plane transport security rules and constructs
// the gRPC server *tls.Config (or returns nil, nil when local_insecure_transport is validly enabled).
func BuildControlTransport(cfg PanelConfig) (*tls.Config, error) {
	if cfg.ControlTLSConfig != nil {
		cloned := cfg.ControlTLSConfig.Clone()
		if cloned.MinVersion == 0 || cloned.MinVersion < tls.VersionTLS12 {
			cloned.MinVersion = tls.VersionTLS12
		}
		return cloned, nil
	}

	certFile := strings.TrimSpace(cfg.ControlTLSCertFile)
	keyFile := strings.TrimSpace(cfg.ControlTLSKeyFile)
	clientCAFile := strings.TrimSpace(cfg.ControlTLSClientCAFile)

	if certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			return nil, errors.New("both control TLS cert file and key file must be configured")
		}
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("load control TLS keypair: %w", err)
		}
		tlsCfg := &tls.Config{
			MinVersion:   tls.VersionTLS12,
			Certificates: []tls.Certificate{cert},
		}
		if clientCAFile != "" {
			pemBytes, err := os.ReadFile(clientCAFile)
			if err != nil {
				return nil, fmt.Errorf("read control TLS client CA file: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pemBytes) {
				return nil, fmt.Errorf("parse control TLS client CA PEM from %q", clientCAFile)
			}
			tlsCfg.ClientCAs = pool
			tlsCfg.ClientAuth = tls.RequireAndVerifyClientCert
		}
		return tlsCfg, nil
	}

	if !cfg.LocalInsecureTransport {
		return nil, ErrControlTLSRequired
	}
	if err := ValidateInsecureControlAddr(cfg.ControlAddr, cfg.ControlInsecurePrivateCIDRs); err != nil {
		return nil, err
	}
	return nil, nil
}

// ValidateInsecureControlAddr ensures insecure control-plane listeners are strictly restricted to
// UDS, loopback (127.0.0.0/8, ::1, localhost), or an explicitly configured isolated RFC1918/ULA private CIDR.
func ValidateInsecureControlAddr(addr string, allowedPrivateCIDRs []string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return fmt.Errorf("%w: empty control address", ErrInsecurePublicControlAddr)
	}
	if strings.HasPrefix(addr, "unix://") {
		if strings.TrimSpace(strings.TrimPrefix(addr, "unix://")) == "" {
			return fmt.Errorf("%w: empty unix socket path", ErrInsecurePublicControlAddr)
		}
		return nil
	}

	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%w: invalid control address %q: %v", ErrInsecurePublicControlAddr, addr, err)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("%w: wildcard listen address %q", ErrInsecurePublicControlAddr, addr)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}

	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: non-loopback host %q", ErrInsecurePublicControlAddr, host)
	}
	ip = ip.Unmap()
	if ip.IsUnspecified() {
		return fmt.Errorf("%w: unspecified address %q", ErrInsecurePublicControlAddr, addr)
	}
	if ip.IsLoopback() {
		return nil
	}
	if ip.IsPrivate() && len(allowedPrivateCIDRs) > 0 {
		prefixes, err := parseStrictPrivateCIDRs(allowedPrivateCIDRs)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInsecurePublicControlAddr, err)
		}
		for _, p := range prefixes {
			if p.Contains(ip) {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: address %q is not loopback or UDS", ErrInsecurePublicControlAddr, addr)
}

func parseStrictPrivateCIDRs(entries []string) ([]netip.Prefix, error) {
	prefixes, err := ParseTrustedProxies(entries)
	if err != nil {
		return nil, err
	}
	for _, p := range prefixes {
		if p.Bits() == 0 || !p.Addr().Unmap().IsPrivate() {
			return nil, fmt.Errorf("CIDR %q is not a strictly private network", p.String())
		}
	}
	return prefixes, nil
}

// ListenControl opens a TCP or Unix Domain Socket listener for Panel's gRPC control plane.
func ListenControl(addr string) (net.Listener, func(), error) {
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		_ = os.Remove(sockPath)
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			return nil, nil, err
		}
		cleanup := func() { _ = os.Remove(sockPath) }
		return ln, cleanup, nil
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	return ln, func() {}, nil
}

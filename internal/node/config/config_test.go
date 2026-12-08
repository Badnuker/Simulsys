package config

import (
	"errors"
	"net"
	"testing"
)

func TestLoadNodeConfigFromEnv_AllowedInsecurePrivateCIDRs(t *testing.T) {
	t.Setenv("SIMULSYS_ALLOWED_INSECURE_PRIVATE_CIDRS", " 172.30.0.0/24 , 10.20.0.0/16 , ")

	cfg := LoadNodeConfigFromEnv()
	if len(cfg.AllowedInsecurePrivateCIDRs) != 2 {
		t.Fatalf("expected 2 CIDRs, got %v", cfg.AllowedInsecurePrivateCIDRs)
	}
	if cfg.AllowedInsecurePrivateCIDRs[0] != "172.30.0.0/24" || cfg.AllowedInsecurePrivateCIDRs[1] != "10.20.0.0/16" {
		t.Fatalf("unexpected CIDRs: %v", cfg.AllowedInsecurePrivateCIDRs)
	}
}

func TestValidateInsecurePanelAddr_HostnameDNSAllowlist(t *testing.T) {
	origLookup := LookupIPFn
	t.Cleanup(func() { LookupIPFn = origLookup })

	t.Run("all resolved IPs private and in allowlist passes", func(t *testing.T) {
		LookupIPFn = func(host string) ([]net.IP, error) {
			if host != "panel" {
				t.Fatalf("unexpected lookup host %q", host)
			}
			return []net.IP{net.ParseIP("172.30.0.10"), net.ParseIP("172.30.0.11")}, nil
		}
		if err := ValidateInsecurePanelAddr("panel:2078", []string{"172.30.0.0/24"}); err != nil {
			t.Fatalf("expected allowlisted private hostname to pass, got: %v", err)
		}
	})

	t.Run("resolved public IP rejected", func(t *testing.T) {
		LookupIPFn = func(host string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("172.30.0.10"), net.ParseIP("8.8.8.8")}, nil
		}
		err := ValidateInsecurePanelAddr("panel:2078", []string{"172.30.0.0/24"})
		if !errors.Is(err, ErrInsecureRemoteTarget) {
			t.Fatalf("expected ErrInsecureRemoteTarget for public IP, got: %v", err)
		}
	})

	t.Run("resolved non-allowlisted private IP rejected", func(t *testing.T) {
		LookupIPFn = func(host string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("172.30.0.10"), net.ParseIP("10.0.0.5")}, nil
		}
		err := ValidateInsecurePanelAddr("panel:2078", []string{"172.30.0.0/24"})
		if !errors.Is(err, ErrInsecureRemoteTarget) {
			t.Fatalf("expected ErrInsecureRemoteTarget for non-allowlisted private IP, got: %v", err)
		}
	})

	t.Run("empty DNS resolution rejected", func(t *testing.T) {
		LookupIPFn = func(host string) ([]net.IP, error) {
			return nil, nil
		}
		err := ValidateInsecurePanelAddr("panel:2078", []string{"172.30.0.0/24"})
		if !errors.Is(err, ErrInsecureRemoteTarget) {
			t.Fatalf("expected ErrInsecureRemoteTarget for empty DNS resolution, got: %v", err)
		}
	})

	t.Run("DNS lookup error rejected", func(t *testing.T) {
		LookupIPFn = func(host string) ([]net.IP, error) {
			return nil, errors.New("no such host")
		}
		err := ValidateInsecurePanelAddr("panel:2078", []string{"172.30.0.0/24"})
		if !errors.Is(err, ErrInsecureRemoteTarget) {
			t.Fatalf("expected ErrInsecureRemoteTarget for DNS lookup failure, got: %v", err)
		}
	})

	t.Run("hostname without allowlist rejected", func(t *testing.T) {
		called := false
		LookupIPFn = func(host string) ([]net.IP, error) {
			called = true
			return []net.IP{net.ParseIP("172.30.0.10")}, nil
		}
		err := ValidateInsecurePanelAddr("panel:2078", nil)
		if !errors.Is(err, ErrInsecureRemoteTarget) {
			t.Fatalf("expected ErrInsecureRemoteTarget without allowlist, got: %v", err)
		}
		if called {
			t.Fatal("expected DNS lookup not to be called when allowedPrivateCIDRs is empty")
		}
	})
}

func TestBuildDialCredentials_LocalInsecureTransportFalseUsesTLS(t *testing.T) {
	origLookup := LookupIPFn
	t.Cleanup(func() { LookupIPFn = origLookup })

	called := false
	LookupIPFn = func(host string) ([]net.IP, error) {
		called = true
		return []net.IP{net.ParseIP("172.30.0.10")}, nil
	}

	creds, err := BuildDialCredentials(NodeConfig{
		PanelAddr:                   "panel:2078",
		LocalInsecureTransport:      false,
		AllowedInsecurePrivateCIDRs: []string{"172.30.0.0/24"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if creds.Info().SecurityProtocol != "tls" {
		t.Fatalf("expected tls when LocalInsecureTransport=false, got %q", creds.Info().SecurityProtocol)
	}
	if called {
		t.Fatal("expected insecure DNS allowlist path not to run when LocalInsecureTransport=false")
	}
}

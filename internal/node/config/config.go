package config

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"simulsys/internal/node/pool"
)

const (
	DefaultOpsAddr          = "127.0.0.1:2080"
	DefaultDrainTimeout     = 60 * time.Second
	DefaultMinFreeDiskBytes = 100 * 1024 * 1024 // 100 MiB
	DefaultLogLevel         = "info"
	DefaultLogFormat        = "json"
)

var (
	ErrTLSRequired          = errors.New("node control transport requires TLS unless local_insecure_transport is enabled for loopback/UDS/private-network deployment")
	ErrInsecureRemoteTarget = errors.New("local_insecure_transport is forbidden for remote/LAN/public panel addresses")
)

// LookupIPFn resolves a hostname to IP addresses during insecure private-CIDR validation.
// Overridable in tests.
var LookupIPFn = net.LookupIP

// NodeConfig holds runtime configuration for the non-privileged simulsys-node binary.
type NodeConfig struct {
	PanelAddr                   string
	OpsAddr                     string
	WorkDir                     string
	DataDir                     string
	BlobsDir                    string
	StagingDir                  string
	BundledPluginsDir           string
	PluginsDir                  string
	GoJudgeAddr                 string
	HostServiceAddr             string
	IsolatedCPUs                string
	PipeProxyCPU                string
	SidecarProbeInterval        time.Duration
	MaxProcessGroupClockLimitMs int64
	NodeName                    string
	EnrollmentToken             string
	NodeID                      string
	NodeCredential              string
	CredentialFile              string
	EnabledPlugins              []string
	Capabilities                []string
	PoolCapacity                pool.Capacity
	DrainTimeout                time.Duration
	MinFreeDiskBytes            uint64
	LocalInsecureTransport      bool
	AllowedInsecurePrivateCIDRs []string
	TLSCAFile                   string
	TLSCertFile                 string
	TLSKeyFile                  string
	TLSServerName               string
	TLSConfig                   *tls.Config
	OpsBearerToken              string
	LogLevel                    string
	LogFormat                   string
}

// DefaultNodeConfig returns NodeConfig populated with the default deployment settings.
func DefaultNodeConfig() NodeConfig {
	hostname, _ := os.Hostname()
	return NodeConfig{
		PanelAddr:        "127.0.0.1:2078",
		OpsAddr:          DefaultOpsAddr,
		WorkDir:          "./node-work",
		NodeName:         hostname,
		PoolCapacity:     pool.DefaultCapacity(),
		DrainTimeout:     DefaultDrainTimeout,
		MinFreeDiskBytes: DefaultMinFreeDiskBytes,
		LogLevel:         DefaultLogLevel,
		LogFormat:        DefaultLogFormat,
	}
}

// LoadNodeConfigFromEnv loads NodeConfig from SIMULSYS_NODE_* environment variables.
func LoadNodeConfigFromEnv() NodeConfig {
	cfg := DefaultNodeConfig()
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_PANEL_ADDR")); v != "" {
		cfg.PanelAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_OPS_ADDR")); v != "" {
		cfg.OpsAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_WORK_DIR")); v != "" {
		cfg.WorkDir = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_DATA_DIR")); v != "" {
		cfg.DataDir = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_BLOBS_DIR")); v != "" {
		cfg.BlobsDir = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_STAGING_DIR")); v != "" {
		cfg.StagingDir = v
	}
	cfg.BundledPluginsDir = strings.TrimSpace(os.Getenv("SIMULSYS_BUNDLED_PLUGINS_DIR"))
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_PLUGINS_DIR")); v != "" {
		cfg.PluginsDir = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_GO_JUDGE_ADDR")); v != "" {
		cfg.GoJudgeAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_HOST_SERVICE_ADDR")); v != "" {
		cfg.HostServiceAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_ISOLATED_CPUS")); v != "" {
		cfg.IsolatedCPUs = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_PIPE_PROXY_CPU")); v != "" {
		cfg.PipeProxyCPU = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_NAME")); v != "" {
		cfg.NodeName = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_ENROLLMENT_TOKEN")); v != "" {
		cfg.EnrollmentToken = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_ID")); v != "" {
		cfg.NodeID = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_CREDENTIAL")); v != "" {
		cfg.NodeCredential = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_CREDENTIAL_FILE")); v != "" {
		cfg.CredentialFile = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_ENABLED_PLUGINS")); v != "" {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cfg.EnabledPlugins = append(cfg.EnabledPlugins, p)
			}
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_NODE_CAPABILITIES")); v != "" {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cfg.Capabilities = append(cfg.Capabilities, p)
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("SIMULSYS_LOCAL_INSECURE_TRANSPORT")), "true") {
		cfg.LocalInsecureTransport = true
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_ALLOWED_INSECURE_PRIVATE_CIDRS")); v != "" {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cfg.AllowedInsecurePrivateCIDRs = append(cfg.AllowedInsecurePrivateCIDRs, p)
			}
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_TLS_CA_FILE")); v != "" {
		cfg.TLSCAFile = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_TLS_CERT_FILE")); v != "" {
		cfg.TLSCertFile = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_TLS_KEY_FILE")); v != "" {
		cfg.TLSKeyFile = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_TLS_SERVER_NAME")); v != "" {
		cfg.TLSServerName = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_DRAIN_TIMEOUT_SECONDS")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			cfg.DrainTimeout = time.Duration(secs) * time.Second
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_POOL_LIGHTWEIGHT_SLOTS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.PoolCapacity.LightweightSlots = int32(n)
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_POOL_ISOLATED_SLOTS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.PoolCapacity.IsolatedSingleSlots = int32(n)
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_POOL_ISOLATED_MEMORY_MB")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			cfg.PoolCapacity.IsolatedSingleMemoryMB = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_POOL_HEAVY_CPU_CORES")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			cfg.PoolCapacity.HeavyParallelCPUCores = int32(n)
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_POOL_HEAVY_MEMORY_MB")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			cfg.PoolCapacity.HeavyParallelMemoryMB = n
		}
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_OPS_BEARER_TOKEN")); v != "" {
		cfg.OpsBearerToken = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_LOG_LEVEL")); v != "" {
		cfg.LogLevel = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_LOG_FORMAT")); v != "" {
		cfg.LogFormat = v
	}
	return cfg
}

// EffectiveCredentialFile returns the configured or default path for persisting Node Credential.
func (c NodeConfig) EffectiveCredentialFile() string {
	if strings.TrimSpace(c.CredentialFile) != "" {
		return c.CredentialFile
	}
	if strings.TrimSpace(c.WorkDir) == "" {
		return "node_credential.json"
	}
	return filepath.Join(c.WorkDir, "node_credential.json")
}

// BuildDialCredentials validates transport security and builds gRPC client TransportCredentials.
func BuildDialCredentials(cfg NodeConfig) (credentials.TransportCredentials, error) {
	if strings.TrimSpace(cfg.PanelAddr) == "" {
		return nil, errors.New("node config: PanelAddr is required")
	}

	if cfg.TLSConfig != nil {
		cloned := cfg.TLSConfig.Clone()
		if cloned.MinVersion == 0 || cloned.MinVersion < tls.VersionTLS12 {
			cloned.MinVersion = tls.VersionTLS12
		}
		return credentials.NewTLS(cloned), nil
	}

	hasTLSFiles := strings.TrimSpace(cfg.TLSCAFile) != "" ||
		strings.TrimSpace(cfg.TLSCertFile) != "" ||
		strings.TrimSpace(cfg.TLSKeyFile) != ""

	if hasTLSFiles || !cfg.LocalInsecureTransport {
		// If local_insecure_transport is false and no explicit CA/cert is provided on loopback/non-loopback,
		// use system root CAs with TLS 1.2+ (standard TLS mode).
		if strings.TrimSpace(cfg.TLSCertFile) != "" || strings.TrimSpace(cfg.TLSKeyFile) != "" {
			if strings.TrimSpace(cfg.TLSCertFile) == "" || strings.TrimSpace(cfg.TLSKeyFile) == "" {
				return nil, errors.New("both TLS cert file and key file must be provided for mTLS")
			}
		}
		tlsCfg := &tls.Config{
			MinVersion: tls.VersionTLS12,
			ServerName: strings.TrimSpace(cfg.TLSServerName),
		}
		if strings.TrimSpace(cfg.TLSCAFile) != "" {
			pemBytes, err := os.ReadFile(cfg.TLSCAFile)
			if err != nil {
				return nil, fmt.Errorf("read TLS CA file: %w", err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(pemBytes) {
				return nil, fmt.Errorf("parse TLS CA PEM from %q", cfg.TLSCAFile)
			}
			tlsCfg.RootCAs = pool
		}
		if strings.TrimSpace(cfg.TLSCertFile) != "" {
			cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
			if err != nil {
				return nil, fmt.Errorf("load node mTLS keypair: %w", err)
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}
		return credentials.NewTLS(tlsCfg), nil
	}

	// LocalInsecureTransport == true and no TLS files -> validate PanelAddr is strictly local (UDS/loopback/allowed private CIDR).
	if err := ValidateInsecurePanelAddr(cfg.PanelAddr, cfg.AllowedInsecurePrivateCIDRs); err != nil {
		return nil, err
	}
	return insecure.NewCredentials(), nil
}

// ValidateInsecurePanelAddr ensures plaintext dialing is only permitted to UDS, loopback,
// or explicitly allowed private CIDRs (including service hostnames whose DNS records ALL
// resolve to private IPs within the allowlist).
func ValidateInsecurePanelAddr(addr string, allowedPrivateCIDRs []string) error {
	addr = strings.TrimSpace(addr)
	if strings.HasPrefix(addr, "unix://") {
		if strings.TrimSpace(strings.TrimPrefix(addr, "unix://")) == "" {
			return fmt.Errorf("%w: empty unix socket path", ErrInsecureRemoteTarget)
		}
		return nil
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%w: invalid panel address %q", ErrInsecureRemoteTarget, addr)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("%w: empty panel host in %q", ErrInsecureRemoteTarget, addr)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}

	prefixes := parseAllowedPrivatePrefixes(allowedPrivateCIDRs)
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.IsLoopback() {
			return nil
		}
		if isAllowedPrivateIP(ip, prefixes) {
			return nil
		}
		return fmt.Errorf("%w: non-loopback address %q requires TLS", ErrInsecureRemoteTarget, addr)
	}

	if len(prefixes) == 0 {
		return fmt.Errorf("%w: remote host %q requires TLS", ErrInsecureRemoteTarget, host)
	}
	lookup := LookupIPFn
	if lookup == nil {
		lookup = net.LookupIP
	}
	ips, err := lookup(host)
	if err != nil {
		return fmt.Errorf("%w: resolve panel host %q: %v", ErrInsecureRemoteTarget, host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("%w: panel host %q resolved to no IP addresses", ErrInsecureRemoteTarget, host)
	}
	for _, rawIP := range ips {
		ip, ok := netip.AddrFromSlice(rawIP)
		if !ok {
			return fmt.Errorf("%w: panel host %q resolved to invalid IP %q", ErrInsecureRemoteTarget, host, rawIP.String())
		}
		ip = ip.Unmap()
		if !isAllowedPrivateIP(ip, prefixes) {
			return fmt.Errorf("%w: panel host %q resolved to disallowed IP %s", ErrInsecureRemoteTarget, host, ip.String())
		}
	}
	return nil
}

func parseAllowedPrivatePrefixes(entries []string) []netip.Prefix {
	var prefixes []netip.Prefix
	for _, raw := range entries {
		p, err := netip.ParsePrefix(strings.TrimSpace(raw))
		if err == nil && p.Bits() > 0 && p.Addr().Unmap().IsPrivate() {
			prefixes = append(prefixes, p)
		}
	}
	return prefixes
}

func isAllowedPrivateIP(ip netip.Addr, prefixes []netip.Prefix) bool {
	if !ip.IsPrivate() || len(prefixes) == 0 {
		return false
	}
	for _, p := range prefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

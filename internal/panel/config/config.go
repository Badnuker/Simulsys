package config

import (
	"crypto/tls"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultHTTPAddr              = ":2077"
	DefaultControlAddr           = ":2078"
	DefaultOpsAddr               = "127.0.0.1:2079"
	DefaultSessionTTL            = 7 * 24 * time.Hour
	DefaultSessionCacheTTL       = 60 * time.Second
	DefaultSessionDebounce       = 15 * time.Minute
	DefaultGCInterval            = 10 * time.Minute
	DefaultGCGracePeriod         = time.Hour
	DefaultMinFreeStorageBytes   = uint64(1 << 30) // 1 GiB
	DefaultMinFreeStoragePercent = 10.0
	DefaultLogLevel              = "info"
	DefaultLogFormat             = "json"
)

// BootstrapAdminConfig specifies credentials for idempotent first-start Admin creation.
type BootstrapAdminConfig struct {
	Username    string
	Email       string
	DisplayName string
	Password    string
}

// Enabled reports whether bootstrap admin creation is configured.
func (b BootstrapAdminConfig) Enabled() bool {
	return strings.TrimSpace(b.Username) != "" && strings.TrimSpace(b.Password) != ""
}

// PanelConfig holds runtime configuration for simulsys-panel.
type PanelConfig struct {
	DatabaseURL                 string
	HTTPAddr                    string
	ControlAddr                 string
	OpsAddr                     string
	StorageDir                  string
	PublicBaseURL               string
	InternalDataBaseURL         string
	LocalInsecureTransport      bool
	ControlTLSCertFile          string
	ControlTLSKeyFile           string
	ControlTLSClientCAFile      string
	ControlTLSConfig            *tls.Config
	ControlInsecurePrivateCIDRs []string
	SkipAutoMigrate             bool
	TrustedProxies              []string
	SessionTTL                  time.Duration
	SessionCacheTTL             time.Duration
	SessionDebounce             time.Duration
	DataTokenSecret             string
	GCInterval                  time.Duration
	GCGracePeriod               time.Duration
	DisableBackgroundGC         bool
	BootstrapAdmin              BootstrapAdminConfig
	BootstrapEnrollmentToken    string
	BundledPluginsDir           string
	BootstrapPluginsDir         string
	UnmatchableWaitTimeout      time.Duration
	OpsBearerToken              string
	LogLevel                    string
	LogFormat                   string
	MinFreeStorageBytes         uint64
}

// DefaultPanelConfig returns PanelConfig populated with the default deployment settings.
func DefaultPanelConfig() PanelConfig {
	return PanelConfig{
		HTTPAddr:            DefaultHTTPAddr,
		ControlAddr:         DefaultControlAddr,
		OpsAddr:             DefaultOpsAddr,
		StorageDir:          "./storage",
		SessionTTL:          DefaultSessionTTL,
		SessionCacheTTL:     DefaultSessionCacheTTL,
		SessionDebounce:     DefaultSessionDebounce,
		GCInterval:          DefaultGCInterval,
		GCGracePeriod:       DefaultGCGracePeriod,
		LogLevel:            DefaultLogLevel,
		LogFormat:           DefaultLogFormat,
		MinFreeStorageBytes: DefaultMinFreeStorageBytes,
	}
}

// LoadPanelConfigFromEnv loads PanelConfig from standard SIMULSYS_* environment variables.
func LoadPanelConfigFromEnv() PanelConfig {
	cfg := DefaultPanelConfig()
	if v := strings.TrimSpace(os.Getenv("DATABASE_URL")); v != "" {
		cfg.DatabaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_DATABASE_URL")); v != "" {
		cfg.DatabaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_HTTP_ADDR")); v != "" {
		cfg.HTTPAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_CONTROL_ADDR")); v != "" {
		cfg.ControlAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_OPS_ADDR")); v != "" {
		cfg.OpsAddr = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_STORAGE_DIR")); v != "" {
		cfg.StorageDir = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_DATA_TOKEN_SECRET")); v != "" {
		cfg.DataTokenSecret = v
	}
	if v := strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")); v != "" {
		cfg.PublicBaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("INTERNAL_DATA_BASE_URL")); v != "" {
		cfg.InternalDataBaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("TRUSTED_PROXIES")); v != "" {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cfg.TrustedProxies = append(cfg.TrustedProxies, p)
			}
		}
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("SIMULSYS_SKIP_AUTO_MIGRATE")), "true") {
		cfg.SkipAutoMigrate = true
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("SIMULSYS_LOCAL_INSECURE_TRANSPORT")), "true") {
		cfg.LocalInsecureTransport = true
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_CONTROL_TLS_CERT_FILE")); v != "" {
		cfg.ControlTLSCertFile = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_CONTROL_TLS_KEY_FILE")); v != "" {
		cfg.ControlTLSKeyFile = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_CONTROL_TLS_CLIENT_CA_FILE")); v != "" {
		cfg.ControlTLSClientCAFile = v
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_CONTROL_INSECURE_PRIVATE_CIDRS")); v != "" {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				cfg.ControlInsecurePrivateCIDRs = append(cfg.ControlInsecurePrivateCIDRs, p)
			}
		}
	}
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("SIMULSYS_UNMATCHABLE_WAIT_TIMEOUT"))); err == nil && d > 0 {
		cfg.UnmatchableWaitTimeout = d
	}

	cfg.BootstrapAdmin = BootstrapAdminConfig{
		Username:    strings.TrimSpace(os.Getenv("SIMULSYS_BOOTSTRAP_ADMIN_USERNAME")),
		Email:       strings.TrimSpace(os.Getenv("SIMULSYS_BOOTSTRAP_ADMIN_EMAIL")),
		DisplayName: strings.TrimSpace(os.Getenv("SIMULSYS_BOOTSTRAP_ADMIN_DISPLAY_NAME")),
		Password:    os.Getenv("SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD"),
	}
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN")); v != "" {
		cfg.BootstrapEnrollmentToken = v
	}
	cfg.BundledPluginsDir = strings.TrimSpace(os.Getenv("SIMULSYS_BUNDLED_PLUGINS_DIR"))
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_BOOTSTRAP_PLUGINS_DIR")); v != "" {
		cfg.BootstrapPluginsDir = v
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
	if v := strings.TrimSpace(os.Getenv("SIMULSYS_MIN_FREE_STORAGE_BYTES")); v != "" {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil {
			cfg.MinFreeStorageBytes = n
		}
	}
	return cfg
}

// ParseTrustedProxies parses CIDR prefixes or single IP addresses into netip.Prefix entries.
func ParseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	prefixes := make([]netip.Prefix, 0, len(entries))
	for _, raw := range entries {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("invalid trusted proxy CIDR %q: %w", s, err)
			}
			prefixes = append(prefixes, p)
			continue
		}
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy IP %q: %w", s, err)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

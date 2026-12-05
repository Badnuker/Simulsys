package testkit

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/shared/clock"
)

// PanelHarness runs a real Panel against an isolated PostgreSQL 16+ database on 3 ephemeral ports
// with an injected FakeClock and typed HTTP client helpers.
type PanelHarness struct {
	DB            *TestDB
	Clock         *clock.FakeClock
	Panel         *app.Panel
	StorageDir    string
	Config        config.PanelConfig
	AdminUsername string
	AdminEmail    string
	AdminPassword string

	panelOpts  []app.Option
	httpClient *http.Client
}

// HarnessOption customizes PanelHarness startup.
type HarnessOption func(*harnessSettings)

type harnessSettings struct {
	initialTime time.Time
	mutateCfg   func(*config.PanelConfig)
	panelOpts   []app.Option
}

// WithInitialTime sets the FakeClock starting timestamp.
func WithInitialTime(t time.Time) HarnessOption {
	return func(s *harnessSettings) {
		s.initialTime = t
	}
}

// WithConfigMutator modifies the default PanelConfig before starting Panel.
func WithConfigMutator(fn func(*config.PanelConfig)) HarnessOption {
	return func(s *harnessSettings) {
		s.mutateCfg = fn
	}
}

// WithPanelOptions appends app.Option values passed to app.NewPanel on start and restart.
func WithPanelOptions(opts ...app.Option) HarnessOption {
	return func(s *harnessSettings) {
		s.panelOpts = append(s.panelOpts, opts...)
	}
}

// NewPanelHarness creates an isolated PostgreSQL database, starts a real Panel on 3 ephemeral
// ports with a bootstrapped Admin, and registers graceful shutdown cleanup.
func NewPanelHarness(t testing.TB, opts ...HarnessOption) *PanelHarness {
	t.Helper()

	settings := harnessSettings{
		initialTime: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&settings)
		}
	}

	tdb := NewTestDB(t)
	fc := clock.NewFake(settings.initialTime)
	storageDir := t.TempDir()
	t.Cleanup(func() { blobstore.MakeTreeWritable(storageDir) })

	cfg := config.DefaultPanelConfig()
	cfg.DatabaseURL = tdb.DSN
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.ControlAddr = "127.0.0.1:0"
	cfg.OpsAddr = "127.0.0.1:0"
	cfg.StorageDir = storageDir
	cfg.LocalInsecureTransport = true
	cfg.BootstrapAdmin = config.BootstrapAdminConfig{
		Username:    "admin",
		Email:       "admin@simulsys.local",
		DisplayName: "Admin",
		Password:    "AdminPass123!",
	}
	if settings.mutateCfg != nil {
		settings.mutateCfg(&cfg)
	}

	h := &PanelHarness{
		DB:            tdb,
		Clock:         fc,
		StorageDir:    storageDir,
		Config:        cfg,
		AdminUsername: cfg.BootstrapAdmin.Username,
		AdminEmail:    cfg.BootstrapAdmin.Email,
		AdminPassword: cfg.BootstrapAdmin.Password,
		panelOpts:     settings.panelOpts,
		httpClient:    &http.Client{Timeout: 10 * time.Second},
	}

	p, err := h.buildAndStartPanel(cfg)
	if err != nil {
		t.Fatalf("testkit: start panel failed: %v", err)
	}
	h.Panel = p

	t.Cleanup(func() {
		if h.Panel != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = h.Panel.Shutdown(ctx)
		}
	})

	return h
}

func (h *PanelHarness) buildAndStartPanel(cfg config.PanelConfig) (*app.Panel, error) {
	allOpts := make([]app.Option, 0, 1+len(h.panelOpts))
	allOpts = append(allOpts, app.WithClock(h.Clock))
	allOpts = append(allOpts, h.panelOpts...)

	p, err := app.NewPanel(cfg, allOpts...)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := p.Start(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

// StartSecondPanel attempts to start a second Panel against the same DB (expecting ErrAdvisoryLockHeld).
func (h *PanelHarness) StartSecondPanel() (*app.Panel, error) {
	cfg := h.Config
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.ControlAddr = "127.0.0.1:0"
	cfg.OpsAddr = "127.0.0.1:0"
	return h.buildAndStartPanel(cfg)
}

// RestartPanel gracefully shuts down the running Panel and starts a fresh Panel against the same DB and storage dir.
func (h *PanelHarness) RestartPanel(t testing.TB, mutateCfg ...func(*config.PanelConfig)) {
	t.Helper()

	if h.Panel != nil {
		shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := h.Panel.Shutdown(shutCtx)
		cancel()
		if err != nil {
			t.Fatalf("testkit: shutdown panel before restart: %v", err)
		}
		h.Panel = nil
	}

	cfg := h.Config
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.ControlAddr = "127.0.0.1:0"
	cfg.OpsAddr = "127.0.0.1:0"
	for _, fn := range mutateCfg {
		if fn != nil {
			fn(&cfg)
		}
	}
	h.Config = cfg

	p, err := h.buildAndStartPanel(cfg)
	if err != nil {
		t.Fatalf("testkit: restart panel failed: %v", err)
	}
	h.Panel = p
}

// BaseURL returns the business & data plane base HTTP URL (e.g., "http://127.0.0.1:54321").
func (h *PanelHarness) BaseURL() string {
	return "http://" + h.Panel.HTTPAddr()
}

// OpsURL returns the local ops base HTTP URL.
func (h *PanelHarness) OpsURL() string {
	return "http://" + h.Panel.OpsAddr()
}

// ControlAddr returns the node control plane gRPC TCP address.
func (h *PanelHarness) ControlAddr() string {
	return h.Panel.ControlAddr()
}

// OpsGET performs a GET request against the Panel Ops listener.
func (h *PanelHarness) OpsGET(t testing.TB, path string) *http.Response {
	t.Helper()
	resp, err := h.httpClient.Get(h.OpsURL() + path)
	if err != nil {
		t.Fatalf("testkit: OpsGET %s failed: %v", path, err)
	}
	return resp
}

// RawRequest performs an unauthenticated HTTP request against the Panel business listener.
func (h *PanelHarness) RawRequest(t testing.TB, method, path string, body any, headers map[string]string, cookies []*http.Cookie) *http.Response {
	t.Helper()
	return doJSONRequest(t, h.httpClient, method, h.BaseURL()+path, body, headers, cookies)
}

// CookieClient represents an authenticated HumanSession browser client with automatic CSRF attachment.
type CookieClient struct {
	harness       *PanelHarness
	SessionCookie *http.Cookie
	CSRFCookie    *http.Cookie
	CSRFToken     string
}

// Login authenticates via POST /api/v1/auth/login and returns a CookieClient.
func (h *PanelHarness) Login(t testing.TB, username, password string) *CookieClient {
	t.Helper()
	resp := h.RawRequest(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": username,
		"password": password,
	}, nil, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("testkit: login as %q failed with status %d", username, resp.StatusCode)
	}

	var sessCookie, csrfCookie *http.Cookie
	for _, c := range resp.Cookies() {
		switch c.Name {
		case httpapi.SessionCookieName:
			sessCookie = c
		case httpapi.CSRFCookieName:
			csrfCookie = c
		}
	}
	if sessCookie == nil || csrfCookie == nil {
		t.Fatalf("testkit: login did not return session and csrf cookies")
	}

	return &CookieClient{
		harness:       h,
		SessionCookie: sessCookie,
		CSRFCookie:    csrfCookie,
		CSRFToken:     csrfCookie.Value,
	}
}

// DoJSON performs a JSON HTTP request as this authenticated HumanSession, automatically adding X-CSRF-Token on mutating methods.
func (c *CookieClient) DoJSON(t testing.TB, method, path string, body any, extraHeaders ...map[string]string) *http.Response {
	t.Helper()
	headers := make(map[string]string)
	switch strings.ToUpper(method) {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		headers[httpapi.CSRFHeaderName] = c.CSRFToken
	}
	for _, eh := range extraHeaders {
		for k, v := range eh {
			headers[k] = v
		}
	}
	cookies := []*http.Cookie{c.SessionCookie}
	if c.CSRFCookie != nil {
		cookies = append(cookies, c.CSRFCookie)
	}
	return doJSONRequest(t, c.harness.httpClient, method, c.harness.BaseURL()+path, body, headers, cookies)
}

// BearerClient represents an authenticated Bearer token client (e.g., PersonalAPIToken).
type BearerClient struct {
	harness *PanelHarness
	token   string
}

// PATClient returns a BearerClient for calling business APIs with a PersonalAPIToken.
func (h *PanelHarness) PATClient(rawToken string) *BearerClient {
	return &BearerClient{
		harness: h,
		token:   rawToken,
	}
}

// DoJSON performs a JSON HTTP request with Authorization: Bearer <token>.
func (c *BearerClient) DoJSON(t testing.TB, method, path string, body any, extraHeaders ...map[string]string) *http.Response {
	t.Helper()
	headers := map[string]string{
		"Authorization": "Bearer " + c.token,
	}
	for _, eh := range extraHeaders {
		for k, v := range eh {
			headers[k] = v
		}
	}
	return doJSONRequest(t, c.harness.httpClient, method, c.harness.BaseURL()+path, body, headers, nil)
}

func doJSONRequest(t testing.TB, client *http.Client, method, fullURL string, body any, headers map[string]string, cookies []*http.Cookie) *http.Response {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("testkit: marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, fullURL, reader)
	if err != nil {
		t.Fatalf("testkit: new request %s %s: %v", method, fullURL, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("testkit: %s %s failed: %v", method, fullURL, err)
	}
	return resp
}

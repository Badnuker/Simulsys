package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/dataplane"
	"simulsys/internal/panel/evaluation"
	"simulsys/internal/panel/httpapi"
	panelmetrics "simulsys/internal/panel/metrics"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/scheduler"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/panel/webui"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/diskspace"
	"simulsys/internal/shared/gradereport"
)

// GRPCRegistrar registers gRPC services onto the Panel node control plane server (:2078).
type GRPCRegistrar func(s *grpc.Server)

var ErrAdvisoryLockLost = errors.New("Panel single-active PostgreSQL lock lost")

// Option configures Panel construction.
type Option func(*Panel)

// WithClock injects a deterministic Clock (defaults to RealClock).
func WithClock(clk clock.Clock) Option {
	return func(p *Panel) {
		if clk != nil {
			p.clk = clk
		}
	}
}

// WithLogger injects a custom slog.Logger.
func WithLogger(l *slog.Logger) Option {
	return func(p *Panel) {
		if l != nil {
			p.logger = l
		}
	}
}

// WithSessionCache injects a custom SessionCache implementation.
func WithSessionCache(cache auth.SessionCache) Option {
	return func(p *Panel) {
		if cache != nil {
			p.sessionCache = cache
		}
	}
}

// WithTokenAuthenticator injects a PersonalAPIToken authenticator.
func WithTokenAuthenticator(ta auth.TokenAuthenticator) Option {
	return func(p *Panel) {
		if ta != nil {
			p.tokenAuth = ta
		}
	}
}

// WithNodeAuthenticator injects a Judge Node credential authenticator for the gRPC control plane.
func WithNodeAuthenticator(na auth.NodeAuthenticator) Option {
	return func(p *Panel) {
		if na != nil {
			p.nodeAuth = na
		}
	}
}

// WithRateLimiter injects a RateLimiter implementation.
func WithRateLimiter(rl auth.RateLimiter) Option {
	return func(p *Panel) {
		if rl != nil {
			p.rateLimiter = rl
		}
	}
}

// WithEventBroker injects an EventBroker implementation.
func WithEventBroker(eb auth.EventBroker) Option {
	return func(p *Panel) {
		if eb != nil {
			p.eventBroker = eb
		}
	}
}

// WithBlobBackend injects a custom BlobStore backend (defaults to LocalFS at cfg.StorageDir).
func WithBlobBackend(b blobstore.BlobStore) Option {
	return func(p *Panel) {
		if b != nil {
			p.blobBackend = b
		}
	}
}

// WithBlobQuotas overrides default storage quotas (useful for tests or custom deployments).
func WithBlobQuotas(q blobstore.Quotas) Option {
	return func(p *Panel) {
		p.blobQuotas = q
	}
}

// WithReadyChecker adds a custom readiness check to /readyz on the Ops port.
func WithReadyChecker(c httpapi.ReadyChecker) Option {
	return func(p *Panel) {
		if c != nil {
			p.extraReadyCheckers = append(p.extraReadyCheckers, c)
		}
	}
}

// WithRouteRegistrar adds a modular RouteRegistrar to the business & data plane router (:2077).
func WithRouteRegistrar(reg httpapi.RouteRegistrar) Option {
	return func(p *Panel) {
		if reg != nil {
			p.extraRouteRegistrars = append(p.extraRouteRegistrars, reg)
		}
	}
}

// WithGRPCRegistrar registers gRPC services on the node control plane server (:2078).
func WithGRPCRegistrar(reg GRPCRegistrar) Option {
	return func(p *Panel) {
		if reg != nil {
			p.grpcRegistrars = append(p.grpcRegistrars, reg)
		}
	}
}

// WithRevisionReferenceChecker plugs in a downstream reference check
// preventing hard deletion of referenced Problem Revisions.
func WithRevisionReferenceChecker(c service.RevisionReferenceChecker) Option {
	return func(p *Panel) {
		if c != nil {
			p.revisionRefCheckers = append(p.revisionRefCheckers, c)
		}
	}
}

// WithGradebookProjector plugs in a same-transaction gradebook projection hook.
func WithGradebookProjector(gp evaluation.GradebookProjector) Option {
	return func(p *Panel) {
		if gp != nil {
			p.gradebookProjectors = append(p.gradebookProjectors, gp)
		}
	}
}

// WithFreeDiskFunc injects a deterministic disk space probe for Panel's storage/ 5th red flag.
func WithFreeDiskFunc(fn diskspace.StatFunc) Option {
	return func(p *Panel) {
		if fn != nil {
			p.freeDiskFn = fn
		}
	}
}

// Panel coordinates the single-active PostgreSQL advisory lock, embedded forward migrations,
// idempotent first-Admin bootstrap, auth/session services, and the three physically isolated listeners.
type Panel struct {
	cfg            config.PanelConfig
	clk            clock.Clock
	logger         *slog.Logger
	trustedProxies []netip.Prefix
	controlTLS     *tls.Config

	sessionCache         auth.SessionCache
	tokenAuth            auth.TokenAuthenticator
	nodeAuth             auth.NodeAuthenticator
	rateLimiter          auth.RateLimiter
	eventBroker          auth.EventBroker
	blobBackend          blobstore.BlobStore
	blobQuotas           blobstore.Quotas
	extraReadyCheckers   []httpapi.ReadyChecker
	extraRouteRegistrars []httpapi.RouteRegistrar
	grpcRegistrars       []GRPCRegistrar
	revisionRefCheckers  []service.RevisionReferenceChecker
	gradebookProjectors  []evaluation.GradebookProjector
	evalLifecycle        *evaluation.Lifecycle
	freeDiskFn           diskspace.StatFunc

	mu            sync.Mutex
	started       bool
	stopStarted   bool
	done          chan struct{}
	shutdownErr   error
	bgCancel      context.CancelFunc
	watchCancel   context.CancelFunc
	advisoryLock  *store.AdvisoryLock
	pool          *pgxpool.Pool
	auditSvc      *auth.AuditService
	authSvc       *auth.Service
	patSvc        *auth.PATService
	userAdminSvc  *auth.UserAdminService
	nodeControl   *controlplane.Service
	scheduler     *scheduler.Scheduler
	pluginSvc     *service.PluginService
	problemSvc    *service.ProblemService
	submissionSvc *service.SubmissionService
	assessmentSvc *service.AssessmentService
	blobSvc       *blobstore.Service
	blobGC        *blobstore.GC
	dataTokens    *dataplane.TokenEngine
	dataHandler   *dataplane.Handler
	authMW        *httpapi.AuthMiddleware

	httpListener    net.Listener
	controlListener net.Listener
	controlCleanup  func()
	opsListener     net.Listener

	httpServer *http.Server
	grpcServer *grpc.Server
	opsServer  *http.Server
	opsHandler *httpapi.OpsHandler
	metricsReg *panelmetrics.Registry
	router     *httpapi.Router

	wg sync.WaitGroup
}

// NewPanel validates configuration and builds a Panel instance (does not connect or bind until Start).
func NewPanel(cfg config.PanelConfig, opts ...Option) (*Panel, error) {
	if cfg.DatabaseURL == "" {
		return nil, errors.New("panel config: DatabaseURL is required")
	}
	if cfg.HTTPAddr == "" {
		cfg.HTTPAddr = config.DefaultHTTPAddr
	}
	if cfg.ControlAddr == "" {
		cfg.ControlAddr = config.DefaultControlAddr
	}
	if cfg.OpsAddr == "" {
		cfg.OpsAddr = config.DefaultOpsAddr
	}
	if cfg.SessionTTL <= 0 {
		cfg.SessionTTL = config.DefaultSessionTTL
	}
	if cfg.SessionCacheTTL <= 0 {
		cfg.SessionCacheTTL = config.DefaultSessionCacheTTL
	}
	if cfg.SessionDebounce <= 0 {
		cfg.SessionDebounce = config.DefaultSessionDebounce
	}
	if cfg.GCInterval <= 0 {
		cfg.GCInterval = config.DefaultGCInterval
	}
	if cfg.GCGracePeriod <= 0 {
		cfg.GCGracePeriod = config.DefaultGCGracePeriod
	}
	if cfg.StorageDir == "" {
		cfg.StorageDir = "./storage"
	}
	if cfg.MinFreeStorageBytes == 0 {
		cfg.MinFreeStorageBytes = config.DefaultMinFreeStorageBytes
	}

	trustedProxies, err := config.ParseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	controlTLS, err := config.BuildControlTransport(cfg)
	if err != nil {
		return nil, err
	}

	p := &Panel{
		cfg:            cfg,
		clk:            clock.NewReal(),
		logger:         slog.Default(),
		trustedProxies: trustedProxies,
		controlTLS:     controlTLS,
		eventBroker:    auth.NewMemoryEventBroker(),
		blobQuotas:     blobstore.DefaultQuotas(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if p.sessionCache == nil {
		p.sessionCache = auth.NewMemorySessionCache(p.clk, cfg.SessionCacheTTL)
	}
	if p.rateLimiter == nil {
		p.rateLimiter = auth.NewMemoryBackoffRateLimiter(p.clk, auth.DefaultBackoffRateLimitConfig())
	}
	return p, nil
}

// Start acquires the single-active PG Advisory Lock, runs migrations (unless skipped),
// bootstraps the first Admin idempotently if configured, and starts the 3 isolated listeners.
func (p *Panel) Start(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started {
		return errors.New("panel already started")
	}

	// 1. Acquire single-active session-level PG Advisory Lock on a dedicated connection.
	lock, err := store.AcquireAdvisoryLock(ctx, p.cfg.DatabaseURL, store.PanelSingleActiveLockKey)
	if err != nil {
		return err
	}

	cleanupOnError := func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if p.opsListener != nil {
			_ = p.opsListener.Close()
		}
		if p.controlListener != nil {
			_ = p.controlListener.Close()
		}
		if p.controlCleanup != nil {
			p.controlCleanup()
		}
		if p.httpListener != nil {
			_ = p.httpListener.Close()
		}
		if p.pool != nil {
			p.pool.Close()
			p.pool = nil
		}
		_ = lock.Release(shutCtx)
	}

	// 2. Open PostgreSQL connection pool with request-scoped pgx timing tracer.
	pgxTracer := panelmetrics.NewPGXTracer()
	pool, err := store.OpenPoolWithTracer(ctx, p.cfg.DatabaseURL, pgxTracer)
	if err != nil {
		cleanupOnError()
		return err
	}
	p.pool = pool
	p.advisoryLock = lock

	// 3. Skipping initialization never bypasses the existing database check.
	if p.cfg.SkipAutoMigrate {
		err = migrations.VerifyExisting(ctx, pool)
	} else {
		_, err = migrations.Run(ctx, pool, p.clk)
	}
	if err != nil {
		cleanupOnError()
		return fmt.Errorf("database initialization: %w", err)
	}

	// 4. Initialize LocalFS BlobStore, audit, PAT, auth, and user-admin services + idempotent first-Admin bootstrap.
	blobBackend := p.blobBackend
	if blobBackend == nil {
		lfs, err := blobstore.NewLocalFS(p.cfg.StorageDir)
		if err != nil {
			cleanupOnError()
			return fmt.Errorf("init localfs blobstore: %w", err)
		}
		blobBackend = lfs
	}
	p.blobSvc = blobstore.NewService(pool, blobBackend, p.clk, p.blobQuotas)
	p.blobGC = blobstore.NewGC(p.blobSvc, p.cfg.GCGracePeriod)
	dataTokens, err := dataplane.NewTokenEngine(p.cfg.DataTokenSecret, p.clk)
	if err != nil {
		cleanupOnError()
		return fmt.Errorf("init data token engine: %w", err)
	}
	p.dataTokens = dataTokens

	p.auditSvc = auth.NewAuditService(pool, p.clk)
	p.patSvc = auth.NewPATService(pool, p.clk)
	p.authSvc = auth.NewService(pool, p.sessionCache, p.clk, p.cfg.SessionTTL, p.cfg.SessionDebounce)
	p.authSvc.SetAuditService(p.auditSvc)
	if p.cfg.BootstrapAdmin.Enabled() {
		if _, err := p.authSvc.BootstrapFirstAdmin(ctx, p.cfg.BootstrapAdmin); err != nil {
			cleanupOnError()
			return fmt.Errorf("bootstrap first admin failed: %w", err)
		}
	}

	dataBaseURLFn := p.DataBaseURL
	p.nodeControl = controlplane.NewService(pool, p.auditSvc, p.clk)
	p.nodeControl.SetDataAccessConfig(
		func(nodeID, requestID, datasetDigest string, ttl time.Duration) (string, error) {
			return p.dataTokens.Issue(dataplane.TokenClaims{
				NodeID:               nodeID,
				ValidationRequestID:  requestID,
				AllowedDatasetDigest: datasetDigest,
			}, ttl)
		},
		dataBaseURLFn,
	)
	p.evalLifecycle = evaluation.NewLifecycle(pool, p.blobSvc)
	for _, gp := range p.gradebookProjectors {
		p.evalLifecycle.AddGradebookProjector(gp)
	}
	p.scheduler = scheduler.New(pool, p.evalLifecycle, p.auditSvc, p.nodeControl, p.dataTokens, dataBaseURLFn, p.clk, p.logger)
	p.scheduler.SetEventBroker(p.eventBroker)
	var workUnitsReady, rejudgeBatchesReady, blobGCReady bool
	if err := p.pool.QueryRow(ctx, `SELECT to_regclass('public.work_units') IS NOT NULL,
		to_regclass('public.rejudge_batches') IS NOT NULL,
		to_regclass('public.blob_objects') IS NOT NULL
			AND to_regclass('public.blob_references') IS NOT NULL
			AND to_regclass('public.dataset_manifests') IS NOT NULL`).Scan(&workUnitsReady, &rejudgeBatchesReady, &blobGCReady); err != nil {
		cleanupOnError()
		return fmt.Errorf("check background task schemas: %w", err)
	}
	if workUnitsReady {
		if err := p.scheduler.Restore(ctx, p.blobSvc, p.cfg.UnmatchableWaitTimeout); err != nil {
			cleanupOnError()
			return fmt.Errorf("restore work unit leases: %w", err)
		}
		p.nodeControl.SetUnmatchableWorkUnitCounter(p.scheduler.UnmatchableCount)
	}
	p.nodeControl.SetStreamHooks(p.scheduler.StreamHooks())
	if p.cfg.BootstrapEnrollmentToken != "" {
		if _, err := p.nodeControl.EnsureBootstrapEnrollmentToken(ctx, p.cfg.BootstrapEnrollmentToken); err != nil {
			cleanupOnError()
			return fmt.Errorf("bootstrap enrollment token failed: %w", err)
		}
	}

	tokenAuth := p.tokenAuth
	if tokenAuth == nil {
		tokenAuth = p.patSvc
	}
	p.authMW = httpapi.NewAuthMiddleware(p.authSvc, tokenAuth, p.trustedProxies)
	p.userAdminSvc = auth.NewUserAdminService(pool, p.sessionCache, p.auditSvc, p.patSvc, p.clk)
	p.pluginSvc = service.NewPluginService(pool, p.auditSvc, p.clk)
	p.pluginSvc.SetBlobService(p.blobSvc)
	if p.cfg.BootstrapPluginsDir != "" {
		if err := p.pluginSvc.BootstrapFromDir(ctx, p.cfg.BootstrapPluginsDir); err != nil {
			cleanupOnError()
			return fmt.Errorf("bootstrap plugins failed: %w", err)
		}
	}
	p.problemSvc = service.NewProblemService(pool, p.pluginSvc, p.blobSvc, p.nodeControl, p.auditSvc, p.clk)
	p.assessmentSvc = service.NewAssessmentService(pool, p.problemSvc, p.auditSvc, p.clk)
	p.submissionSvc = service.NewSubmissionService(service.SubmissionConfig{
		Pool:        pool,
		Plugins:     p.pluginSvc,
		Blobs:       p.blobSvc,
		Assessments: p.assessmentSvc,
		Lifecycle:   p.evalLifecycle,
		Canceler:    p.scheduler,
		Audit:       p.auditSvc,
		Events:      p.eventBroker,
		Enqueuer:    p.scheduler,
		Clock:       p.clk,
	})
	p.evalLifecycle.AddGradebookProjector(p.assessmentSvc)
	p.problemSvc.AddRevisionReferenceChecker(p.submissionSvc.SubmissionStore())
	for _, rc := range p.revisionRefCheckers {
		p.problemSvc.AddRevisionReferenceChecker(rc)
	}
	authHandler := httpapi.NewAuthHandler(p.authSvc, p.authMW, p.trustedProxies)
	authHandler.SetRateLimiter(p.rateLimiter)
	tokenHandler := httpapi.NewTokenHandler(p.patSvc, p.authMW, p.clk)
	adminHandler := httpapi.NewAdminHandler(p.authSvc, p.userAdminSvc, p.auditSvc, p.authMW, p.trustedProxies)
	nodeHandler := httpapi.NewNodeHandler(p.nodeControl, p.authMW, p.trustedProxies)
	pluginHandler := httpapi.NewPluginHandler(p.pluginSvc, p.authMW, p.trustedProxies)
	pluginAssetHandler := httpapi.NewPluginAssetHandler(p.pluginSvc, p.blobSvc, p.authMW, p.cfg.PublicBaseURL, p.trustedProxies)
	problemHandler := httpapi.NewProblemHandler(p.problemSvc, p.authMW, p.trustedProxies)
	submissionHandler := httpapi.NewSubmissionHandler(p.submissionSvc, p.authMW)
	adminDiagnosticsHandler := httpapi.NewAdminDiagnosticsHandler(p.submissionSvc, p.authMW)
	assessmentHandler := httpapi.NewAssessmentHandler(p.assessmentSvc, p.submissionSvc, p.authMW, p.trustedProxies)
	p.dataHandler = dataplane.NewHandler(dataplane.HandlerConfig{
		BlobService:          p.blobSvc,
		GC:                   p.blobGC,
		TokenEngine:          p.dataTokens,
		AuthMiddleware:       p.authMW,
		AuditService:         p.auditSvc,
		TrustedProxies:       p.trustedProxies,
		DatasetAuthorizer:    p.problemSvc,
		SubmissionAuthorizer: p.submissionSvc,
		AttachmentUploads:    p.submissionSvc,
		UploadClock:          p.clk,
		WorkUnitDataActive:   p.scheduler.WorkUnitDataActive,
		ValidationDataActive: p.nodeControl.ValidationDataActive,
	})

	// 5. Bind the three physically separated listeners.
	httpLn, err := net.Listen("tcp", p.cfg.HTTPAddr)
	if err != nil {
		cleanupOnError()
		return fmt.Errorf("listen http (%s): %w", p.cfg.HTTPAddr, err)
	}
	p.httpListener = httpLn

	ctrlLn, ctrlCleanup, err := config.ListenControl(p.cfg.ControlAddr)
	if err != nil {
		cleanupOnError()
		return fmt.Errorf("listen control (%s): %w", p.cfg.ControlAddr, err)
	}
	p.controlListener = ctrlLn
	p.controlCleanup = ctrlCleanup

	opsLn, err := net.Listen("tcp", p.cfg.OpsAddr)
	if err != nil {
		cleanupOnError()
		return fmt.Errorf("listen ops (%s): %w", p.cfg.OpsAddr, err)
	}
	p.opsListener = opsLn

	// 6. Wire routers and servers.
	registrars := make([]httpapi.RouteRegistrar, 0, 13+len(p.extraRouteRegistrars))
	registrars = append(registrars, httpapi.CommandRoutes(p.authMW, pool))
	registrars = append(registrars, authHandler.RegisterRoutes, tokenHandler.RegisterRoutes, adminHandler.RegisterRoutes, nodeHandler.RegisterRoutes, pluginHandler.RegisterRoutes, pluginAssetHandler.RegisterRoutes, problemHandler.RegisterRoutes, submissionHandler.RegisterRoutes, adminDiagnosticsHandler.RegisterRoutes, assessmentHandler.RegisterRoutes, p.dataHandler.RegisterRoutes)
	registrars = append(registrars, dataplane.ProblemImageRoutes(p.authMW, p.blobSvc, p.problemSvc, p.assessmentSvc, p.submissionSvc))
	registrars = append(registrars, p.extraRouteRegistrars...)

	p.router = httpapi.NewRouter(p.clk, registrars...)
	p.router.SetFallback(webui.NewEmbeddedHandler())
	p.httpServer = &http.Server{
		Handler:           p.router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	unauthenticatedNodeMethods := []string{
		"/simulsys.v1.NodeControlService/Enroll",
		"/grpc.health.v1.Health/Check",
		"/grpc.health.v1.Health/Watch",
	}
	getNodeAuth := func() auth.NodeAuthenticator {
		if p.nodeAuth != nil {
			return p.nodeAuth
		}
		return p.nodeControl
	}
	grpcOpts := []grpc.ServerOption{
		grpc.MaxRecvMsgSize(gradereport.MaxAutoReportBytes + 1024*1024),
		grpc.ChainUnaryInterceptor(auth.NodeGRPCUnaryInterceptor(getNodeAuth, unauthenticatedNodeMethods...)),
		grpc.ChainStreamInterceptor(auth.NodeGRPCStreamInterceptor(getNodeAuth, unauthenticatedNodeMethods...)),
	}
	if p.controlTLS != nil {
		grpcOpts = append(grpcOpts, grpc.Creds(credentials.NewTLS(p.controlTLS)))
	}
	p.grpcServer = grpc.NewServer(grpcOpts...)
	simulsysv1.RegisterNodeControlServiceServer(p.grpcServer, p.nodeControl)
	for _, reg := range p.grpcRegistrars {
		reg(p.grpcServer)
	}

	checkers := []httpapi.ReadyChecker{
		httpapi.ReadyCheckFunc{
			CheckName: "postgres",
			Fn: func(ctx context.Context) error {
				var one int
				return p.pool.QueryRow(ctx, "SELECT 1").Scan(&one)
			},
		},
		httpapi.ReadyCheckFunc{
			CheckName: "advisory_lock",
			Fn: func(context.Context) error {
				p.mu.Lock()
				defer p.mu.Unlock()
				return p.shutdownErr
			},
		},
		httpapi.ReadyCheckFunc{
			CheckName: "blobstore",
			Fn: func(ctx context.Context) error {
				return p.blobSvc.CheckReady(ctx)
			},
		},
	}
	checkers = append(checkers, p.extraReadyCheckers...)
	p.opsHandler = httpapi.NewOpsHandler(checkers...)
	p.metricsReg = panelmetrics.NewRegistry(panelmetrics.Collectors{
		QueueSnapshot: func() map[string]panelmetrics.QueueClassSnapshot {
			raw := p.scheduler.QueueSnapshot()
			out := make(map[string]panelmetrics.QueueClassSnapshot, len(raw))
			for cls, st := range raw {
				out[cls] = panelmetrics.QueueClassSnapshot{
					Depth:             st.Depth,
					OldestWaitSeconds: st.OldestWaitSeconds,
				}
			}
			return out
		},
		NodeMetrics: func() []panelmetrics.NodeMetricSample {
			scrapeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			nodes, err := p.nodeControl.ListNodes(scrapeCtx)
			if err != nil {
				snaps := p.nodeControl.OnlineNodes()
				out := make([]panelmetrics.NodeMetricSample, 0, len(snaps))
				for _, sn := range snaps {
					state := "active"
					if sn.Draining {
						state = "draining"
					}
					var lwAvail, lwUsed, isoAvail, isoUsed, heavyAvail, heavyUsed int32
					if sn.AvailableCredits != nil {
						lwAvail = sn.AvailableCredits.GetLightweightSlots()
						isoAvail = sn.AvailableCredits.GetIsolatedSingleSlots()
						heavyAvail = sn.AvailableCredits.GetHeavyParallelCpuCores()
					}
					if sn.TotalCapacity != nil {
						lwUsed = max(0, sn.TotalCapacity.GetLightweightSlots()-lwAvail)
						isoUsed = max(0, sn.TotalCapacity.GetIsolatedSingleSlots()-isoAvail)
						heavyUsed = max(0, sn.TotalCapacity.GetHeavyParallelCpuCores()-heavyAvail)
					}
					out = append(out, panelmetrics.NodeMetricSample{
						NodeID:              sn.NodeID.String(),
						Online:              true,
						State:               state,
						LightweightAvail:    lwAvail,
						LightweightUsed:     lwUsed,
						IsolatedSingleAvail: isoAvail,
						IsolatedSingleUsed:  isoUsed,
						HeavyParallelAvail:  heavyAvail,
						HeavyParallelUsed:   heavyUsed,
					})
				}
				return out
			}
			out := make([]panelmetrics.NodeMetricSample, 0, len(nodes))
			for _, n := range nodes {
				if n.Status == store.NodeStatusRevoked {
					continue
				}
				state := "offline"
				if n.Online {
					if n.Draining {
						state = "draining"
					} else {
						state = "active"
					}
				}
				out = append(out, panelmetrics.NodeMetricSample{
					NodeID:              n.ID.String(),
					Online:              n.Online,
					State:               state,
					LightweightAvail:    n.AvailableCredits.LightweightSlots,
					LightweightUsed:     max(0, n.TotalCapacity.LightweightSlots-n.AvailableCredits.LightweightSlots),
					IsolatedSingleAvail: n.AvailableCredits.IsolatedSingleSlots,
					IsolatedSingleUsed:  max(0, n.TotalCapacity.IsolatedSingleSlots-n.AvailableCredits.IsolatedSingleSlots),
					HeavyParallelAvail:  n.AvailableCredits.HeavyParallelCPUCores,
					HeavyParallelUsed:   max(0, n.TotalCapacity.HeavyParallelCPUCores-n.AvailableCredits.HeavyParallelCPUCores),
				})
			}
			return out
		},
		UnmatchableCount: p.scheduler.PendingUnmatchableEvaluations,
		DBPoolStats:      panelmetrics.PGXPoolStats(p.pool),
	})
	p.blobGC.SetOnRun(p.metricsReg.IncBlobGCRun)
	p.scheduler.SetMetricsObserver(p.metricsReg)
	p.nodeControl.SetQueueStatusProvider(func() map[string]controlplane.QueueClassStatus {
		raw := p.scheduler.QueueSnapshot()
		out := make(map[string]controlplane.QueueClassStatus, len(raw))
		for cls, st := range raw {
			out[cls] = controlplane.QueueClassStatus{
				Depth:             st.Depth,
				OldestWaitSeconds: st.OldestWaitSeconds,
			}
		}
		return out
	})
	p.nodeControl.SetBlobGCStatusProvider(func() controlplane.BlobGCStatus {
		h := p.blobGC.HealthSnapshot()
		return controlplane.BlobGCStatus{
			LastRunAt:           h.LastRunAt,
			LastOutcome:         h.LastOutcome,
			ConsecutiveFailures: h.ConsecutiveFailures,
		}
	})
	p.nodeControl.SetStorageSpaceProvider(p.cfg.StorageDir, p.cfg.MinFreeStorageBytes, config.DefaultMinFreeStoragePercent, p.freeDiskFn)
	p.router.SetRequestTiming(&httpapi.RequestTiming{
		Logger:  p.logger,
		Observe: p.metricsReg.ObserveHTTPRequest,
	})
	p.opsHandler.SetMetricsHandler(p.metricsReg.Handler(), p.cfg.OpsBearerToken)
	p.opsServer = &http.Server{
		Handler:           p.opsHandler,
		ReadHeaderTimeout: 5 * time.Second,
	}

	if err := lock.Ping(ctx); err != nil {
		cleanupOnError()
		return fmt.Errorf("%w: %v", ErrAdvisoryLockLost, err)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	watchCtx, watchCancel := context.WithCancel(context.Background())
	p.started = true
	p.bgCancel = bgCancel
	p.watchCancel = watchCancel
	p.done = make(chan struct{})

	p.wg.Add(3)
	go func() {
		defer p.wg.Done()
		if err := p.httpServer.Serve(p.httpListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			p.logger.Error("panel http server error", "err", err)
		}
	}()
	go func() {
		defer p.wg.Done()
		if err := p.grpcServer.Serve(p.controlListener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			p.logger.Error("panel control grpc server error", "err", err)
		}
	}()
	go func() {
		defer p.wg.Done()
		if err := p.opsServer.Serve(p.opsListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			p.logger.Error("panel ops server error", "err", err)
		}
	}()

	if blobGCReady && !p.cfg.DisableBackgroundGC && p.cfg.GCInterval > 0 {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			p.blobGC.RunBackground(bgCtx, p.cfg.GCInterval, p.logger)
		}()
	}

	if workUnitsReady {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			p.scheduler.Run(bgCtx)
		}()
	}
	if rejudgeBatchesReady {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			p.submissionSvc.RunRejudgeBatches(bgCtx, p.logger)
		}()
	}
	go p.watchSingleActiveLock(watchCtx, lock)

	return nil
}

// Done closes once Panel has stopped serving and released its runtime resources.
func (p *Panel) Done() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done
}

func (p *Panel) watchSingleActiveLock(ctx context.Context, lock *store.AdvisoryLock) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// This monitor does not join p.wg: it owns shutdown on failure.
			checkCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			err := lock.Ping(checkCtx)
			cancel()
			if err != nil && ctx.Err() == nil {
				fatal := fmt.Errorf("%w: %v", ErrAdvisoryLockLost, err)
				p.logger.Error("stopping panel", "err", fatal)
				_ = p.shutdown(context.Background(), fatal)
				return
			}
		}
	}
}

// Shutdown gracefully stops all listeners, closes the DB pool, and releases the single-active lock.
func (p *Panel) Shutdown(ctx context.Context) error {
	return p.shutdown(ctx, nil)
}

func (p *Panel) shutdown(ctx context.Context, fatal error) error {
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil
	}
	done := p.done
	if fatal != nil {
		p.shutdownErr = fatal
	}
	if p.stopStarted {
		p.mu.Unlock()
		if fatal != nil {
			p.closeServing()
		}
		select {
		case <-done:
			p.mu.Lock()
			defer p.mu.Unlock()
			return p.shutdownErr
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	p.stopStarted = true
	p.mu.Unlock()

	p.bgCancel()
	p.nodeControl.CloseAllStreams()
	var errs []error
	if fatal != nil {
		p.closeServing()
	} else {
		stopped := make(chan struct{})
		go func() {
			p.grpcServer.GracefulStop()
			close(stopped)
		}()
		if err := p.httpServer.Shutdown(ctx); err != nil {
			_ = p.httpServer.Close()
			errs = append(errs, err)
		}
		if err := p.opsServer.Shutdown(ctx); err != nil {
			_ = p.opsServer.Close()
			errs = append(errs, err)
		}
		select {
		case <-stopped:
		case <-ctx.Done():
			p.grpcServer.Stop()
		}
	}

	p.watchCancel()
	p.wg.Wait()
	if p.controlCleanup != nil {
		p.controlCleanup()
	}
	p.pool.Close()
	releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := p.advisoryLock.Release(releaseCtx); err != nil && fatal == nil {
		errs = append(errs, fmt.Errorf("release advisory lock: %w", err))
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shutdownErr = errors.Join(append(errs, p.shutdownErr)...)
	close(done)
	return p.shutdownErr
}

func (p *Panel) closeServing() {
	_ = p.httpServer.Close()
	_ = p.opsServer.Close()
	p.grpcServer.Stop()
}

// HTTPAddr returns the bound address of the business & data plane HTTP listener.
func (p *Panel) HTTPAddr() string {
	if p.httpListener == nil {
		return ""
	}
	return p.httpListener.Addr().String()
}

// DataBaseURL returns the base URL advertised to Judge Nodes for data-plane requests.
// Prefers InternalDataBaseURL (avoiding Hairpin NAT in Compose/reverse-proxy deployments)
// and falls back to the bound HTTP listener address.
func (p *Panel) DataBaseURL() string {
	if base := strings.TrimRight(strings.TrimSpace(p.cfg.InternalDataBaseURL), "/"); base != "" {
		return base
	}
	if addr := p.HTTPAddr(); addr != "" {
		return "http://" + addr
	}
	return ""
}

// ControlAddr returns the bound address of the node control plane gRPC listener.
func (p *Panel) ControlAddr() string {
	if p.controlListener == nil {
		return ""
	}
	return p.controlListener.Addr().String()
}

// OpsAddr returns the bound address of the local ops HTTP listener.
func (p *Panel) OpsAddr() string {
	if p.opsListener == nil {
		return ""
	}
	return p.opsListener.Addr().String()
}

// Pool returns the Panel's PostgreSQL pool.
func (p *Panel) Pool() *pgxpool.Pool {
	return p.pool
}

// Clock returns the Panel's Clock.
func (p *Panel) Clock() clock.Clock {
	return p.clk
}

// AuthService returns the Panel's auth service.
func (p *Panel) AuthService() *auth.Service {
	return p.authSvc
}

// AuditService returns the Panel's append-only AuditService for downstream domain services.
func (p *Panel) AuditService() *auth.AuditService {
	return p.auditSvc
}

// AuthMiddleware returns the Panel's authentication middleware for downstream route registrars.
func (p *Panel) AuthMiddleware() *httpapi.AuthMiddleware {
	return p.authMW
}

// SessionCache returns the Panel's SessionCache.
func (p *Panel) SessionCache() auth.SessionCache {
	return p.sessionCache
}

// EventBroker returns the Panel's EventBroker.
func (p *Panel) EventBroker() auth.EventBroker {
	return p.eventBroker
}

// NodeControl returns the Panel's NodeControlService hub.
func (p *Panel) NodeControl() *controlplane.Service {
	return p.nodeControl
}

// BlobService returns the Panel's content-addressed BlobStore service.
func (p *Panel) BlobService() *blobstore.Service {
	return p.blobSvc
}

// BlobGC returns the Panel's two-phase Mark-and-Sweep BlobStore GC runner.
func (p *Panel) BlobGC() *blobstore.GC {
	return p.blobGC
}

// DataTokenEngine returns the Panel's scoped node data-plane token engine.
func (p *Panel) DataTokenEngine() *dataplane.TokenEngine {
	return p.dataTokens
}

// DataPlaneHandler returns the Panel's /data/v1/ handler for registering data authorizers.
func (p *Panel) DataPlaneHandler() *dataplane.Handler {
	return p.dataHandler
}

// PluginService returns the Panel's Plugin Manifest domain service.
func (p *Panel) PluginService() *service.PluginService {
	return p.pluginSvc
}

// ProblemService returns the Panel's Problem, Revision, and ValidateProblem domain service.
func (p *Panel) ProblemService() *service.ProblemService {
	return p.problemSvc
}

// Scheduler returns the Panel's Work Unit scheduler.
func (p *Panel) Scheduler() *scheduler.Scheduler {
	return p.scheduler
}

// SubmissionService returns the Panel's Submission and Evaluation domain service.
func (p *Panel) SubmissionService() *service.SubmissionService {
	return p.submissionSvc
}

// AssessmentService returns the activity policy and gradebook service.
func (p *Panel) AssessmentService() *service.AssessmentService {
	return p.assessmentSvc
}

// MetricsRegistry returns Panel's isolated Prometheus metrics registry.
func (p *Panel) MetricsRegistry() *panelmetrics.Registry {
	return p.metricsReg
}

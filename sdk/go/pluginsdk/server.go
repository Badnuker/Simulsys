package pluginsdk

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

const (
	// EnvListenAddr is the standard environment variable through which Judge Node
	// injects the external Problem Plugin's gRPC listen address (unix:// or host:port).
	EnvListenAddr = "SIMULSYS_PLUGIN_LISTEN_ADDR"
	// EnvHostServiceAddr is the standard environment variable through which Judge Node
	// injects the HostService gRPC callback address.
	EnvHostServiceAddr = "SIMULSYS_HOST_SERVICE_ADDR"
	// EnvStdinShutdown, when set to "1", triggers graceful shutdown if os.Stdin reaches EOF
	// (used on Windows where POSIX SIGTERM cannot be delivered to non-console processes).
	EnvStdinShutdown = "SIMULSYS_PLUGIN_STDIN_SHUTDOWN"

	// DefaultShutdownGrace bounds grpc.Server.GracefulStop before falling back to Stop.
	DefaultShutdownGrace = 4 * time.Second
	// DefaultGRPCMaxMsgMB is the canonical local gRPC message size limit (64 MiB), matching Host Sandbox Broker.
	DefaultGRPCMaxMsgMB = 64
	// DefaultGRPCMaxMsgBytes is DefaultGRPCMaxMsgMB expressed in bytes.
	DefaultGRPCMaxMsgBytes = DefaultGRPCMaxMsgMB * 1024 * 1024
	// PluginServiceName is the canonical protobuf full service name registered on Health.
	PluginServiceName = "simulsys.v1.ProblemPluginService"
)

// Config holds runtime startup configuration for an out-of-process Problem Plugin.
type Config struct {
	ListenAddr    string
	HostAddr      string
	Logger        *slog.Logger
	ShutdownGrace time.Duration
	GRPCMaxMsgMB  int
}

// ParseConfig parses --listen-addr and --host-addr flags, falling back to the standard
// SIMULSYS_PLUGIN_LISTEN_ADDR and SIMULSYS_HOST_SERVICE_ADDR environment variables.
func ParseConfig(args []string) (Config, error) {
	cfg := Config{
		ListenAddr:    strings.TrimSpace(os.Getenv(EnvListenAddr)),
		HostAddr:      strings.TrimSpace(os.Getenv(EnvHostServiceAddr)),
		ShutdownGrace: DefaultShutdownGrace,
	}

	fs := flag.NewFlagSet("simulsys-plugin", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&cfg.ListenAddr, "listen-addr", cfg.ListenAddr, "gRPC listen address (unix:///path or 127.0.0.1:port)")
	fs.StringVar(&cfg.HostAddr, "host-addr", cfg.HostAddr, "Judge Node HostService callback address")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	cfg.ListenAddr = strings.TrimSpace(cfg.ListenAddr)
	cfg.HostAddr = strings.TrimSpace(cfg.HostAddr)
	if cfg.ListenAddr == "" {
		return Config{}, errors.New("pluginsdk: listen address is required (--listen-addr or " + EnvListenAddr + ")")
	}
	return cfg, nil
}

// BasePlugin embeds UnimplementedProblemPluginServiceServer and implements GetManifest
// from a canonical declarative Plugin Manifest JSON document.
type BasePlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	manifestJSON []byte
}

// NewBasePlugin constructs a BasePlugin backed by a copy of manifestJSON.
func NewBasePlugin(manifestJSON []byte) BasePlugin {
	return BasePlugin{manifestJSON: append([]byte(nil), manifestJSON...)}
}

// GetManifest returns the immutable Plugin Manifest JSON for startup handshake verification.
func (b *BasePlugin) GetManifest(_ context.Context, _ *simulsysv1.GetManifestRequest) (*simulsysv1.GetManifestResponse, error) {
	return &simulsysv1.GetManifestResponse{
		ManifestJson: append([]byte(nil), b.manifestJSON...),
	}, nil
}

// Server hosts a ProblemPluginService alongside standard grpc.health.v1.Health
// over local UDS (0600 on Unix) or loopback TCP with graceful shutdown.
type Server struct {
	cfg        Config
	plugin     simulsysv1.ProblemPluginServiceServer
	grpcServer *grpc.Server
	healthSrv  *health.Server

	readyOnce sync.Once
	readyCh   chan struct{}

	mu   sync.RWMutex
	addr string
}

// NewServer creates an external Problem Plugin server scaffold.
func NewServer(cfg Config, plugin simulsysv1.ProblemPluginServiceServer, opts ...grpc.ServerOption) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = DefaultShutdownGrace
	}
	maxMsgBytes := DefaultGRPCMaxMsgBytes
	if cfg.GRPCMaxMsgMB > 0 {
		maxMsgBytes = cfg.GRPCMaxMsgMB * 1024 * 1024
	}
	allOpts := make([]grpc.ServerOption, 0, len(opts)+2)
	allOpts = append(allOpts,
		grpc.MaxRecvMsgSize(maxMsgBytes),
		grpc.MaxSendMsgSize(maxMsgBytes),
	)
	allOpts = append(allOpts, opts...)

	grpcSrv := grpc.NewServer(allOpts...)
	healthSrv := health.NewServer()
	simulsysv1.RegisterProblemPluginServiceServer(grpcSrv, plugin)
	grpc_health_v1.RegisterHealthServer(grpcSrv, healthSrv)

	return &Server{
		cfg:        cfg,
		plugin:     plugin,
		grpcServer: grpcSrv,
		healthSrv:  healthSrv,
		readyCh:    make(chan struct{}),
	}
}

// SetServingStatus updates the grpc.health.v1.Health serving status for both the overall
// empty service name and simulsys.v1.ProblemPluginService.
func (s *Server) SetServingStatus(serving bool) {
	st := grpc_health_v1.HealthCheckResponse_NOT_SERVING
	if serving {
		st = grpc_health_v1.HealthCheckResponse_SERVING
	}
	s.healthSrv.SetServingStatus("", st)
	s.healthSrv.SetServingStatus(PluginServiceName, st)
}

// Ready is closed once the listener is bound, socket permissions are applied,
// health status is set to SERVING, and gRPC serving has started.
func (s *Server) Ready() <-chan struct{} {
	return s.readyCh
}

// Addr returns the bound listen address (with unix:// prefix for Unix domain sockets).
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.addr
}

// Serve binds the configured address, serves gRPC until ctx is canceled, and performs
// bounded graceful shutdown (marking NOT_SERVING first and cleaning up any UDS socket file).
func (s *Server) Serve(ctx context.Context) error {
	ln, boundAddr, unixPath, err := listenLocal(s.cfg.ListenAddr)
	if err != nil {
		return err
	}
	if unixPath != "" {
		defer func() { _ = os.Remove(unixPath) }()
	}

	s.mu.Lock()
	s.addr = boundAddr
	s.mu.Unlock()

	s.SetServingStatus(true)
	s.readyOnce.Do(func() { close(s.readyCh) })

	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- s.grpcServer.Serve(ln)
	}()

	select {
	case err := <-serveErrCh:
		if errors.Is(err, grpc.ErrServerStopped) {
			return nil
		}
		return err
	case <-ctx.Done():
		s.SetServingStatus(false)
		stopped := make(chan struct{})
		go func() {
			s.grpcServer.GracefulStop()
			close(stopped)
		}()
		timer := time.NewTimer(s.cfg.ShutdownGrace)
		defer timer.Stop()
		select {
		case <-stopped:
		case <-timer.C:
			s.grpcServer.Stop()
		}
		err := <-serveErrCh
		if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return err
		}
		return nil
	}
}

// Run serves plugin with signal handling (SIGINT / SIGTERM, plus stdin EOF when
// SIMULSYS_PLUGIN_STDIN_SHUTDOWN=1 is set).
func Run(ctx context.Context, cfg Config, plugin simulsysv1.ProblemPluginServiceServer, opts ...grpc.ServerOption) error {
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	runCtx, cancel := context.WithCancel(sigCtx)
	defer cancel()

	if os.Getenv(EnvStdinShutdown) == "1" {
		go func() {
			buf := make([]byte, 16)
			for {
				_, err := os.Stdin.Read(buf)
				if err != nil {
					cancel()
					return
				}
			}
		}()
	}

	srv := NewServer(cfg, plugin, opts...)
	return srv.Serve(runCtx)
}

func listenLocal(rawAddr string) (ln net.Listener, boundAddr string, unixPath string, err error) {
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		return nil, "", "", errors.New("pluginsdk: empty listen address")
	}
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		if sockPath == "" {
			return nil, "", "", errors.New("pluginsdk: empty unix socket path")
		}
		_ = os.Remove(sockPath)
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			return nil, "", "", fmt.Errorf("pluginsdk: listen unix %q: %w", sockPath, err)
		}
		if runtime.GOOS != "windows" {
			if err := os.Chmod(sockPath, 0o600); err != nil {
				_ = ln.Close()
				_ = os.Remove(sockPath)
				return nil, "", "", fmt.Errorf("pluginsdk: chmod 0600 unix socket %q: %w", sockPath, err)
			}
		}
		return ln, "unix://" + sockPath, sockPath, nil
	}

	tcpAddr := strings.TrimPrefix(addr, "tcp://")
	ln, err = net.Listen("tcp", tcpAddr)
	if err != nil {
		return nil, "", "", fmt.Errorf("pluginsdk: listen tcp %q: %w", tcpAddr, err)
	}
	return ln, ln.Addr().String(), "", nil
}

// DialLocalGRPC dials a local UDS (unix://) or loopback TCP gRPC endpoint without TLS.
func DialLocalGRPC(rawAddr string, extraOpts ...grpc.DialOption) (*grpc.ClientConn, error) {
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		return nil, errors.New("pluginsdk: empty gRPC target address")
	}
	opts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(DefaultGRPCMaxMsgBytes),
			grpc.MaxCallSendMsgSize(DefaultGRPCMaxMsgBytes),
		),
	}
	var target string
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		if sockPath == "" {
			return nil, errors.New("pluginsdk: empty unix socket path")
		}
		target = "passthrough:///unix"
		opts = append(opts, grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sockPath)
		}))
	} else {
		target = strings.TrimPrefix(addr, "tcp://")
	}
	opts = append(opts, extraOpts...)
	return grpc.NewClient(target, opts...)
}

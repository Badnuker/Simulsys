package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/logging"
)

func main() {
	envCfg := config.LoadPanelConfigFromEnv()
	logger := logging.NewLogger(os.Stdout, envCfg.LogLevel, envCfg.LogFormat)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		logger.Error("simulsys-panel exited with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	return runWithHooks(ctx, args, nil)
}

func runWithHooks(ctx context.Context, args []string, onStarted func(opsAddr string)) error {
	if len(args) > 0 {
		switch args[0] {
		case "migrate":
			return runMigrate(ctx, args[1:])
		case "bootstrap-admin":
			return runBootstrapAdmin(ctx, args[1:])
		case "rebuild-datasets":
			return runRebuildDatasets(ctx, args[1:])
		}
	}
	return runServe(ctx, args, onStarted)
}

func runServe(ctx context.Context, args []string, onStarted func(opsAddr string)) error {
	cfg := config.LoadPanelConfigFromEnv()

	fs := flag.NewFlagSet("simulsys-panel", flag.ContinueOnError)
	fs.StringVar(&cfg.DatabaseURL, "database-url", cfg.DatabaseURL, "PostgreSQL 16+ connection string")
	fs.StringVar(&cfg.HTTPAddr, "http-addr", cfg.HTTPAddr, "Business & data plane listen address")
	fs.StringVar(&cfg.ControlAddr, "control-addr", cfg.ControlAddr, "Node control plane gRPC listen address")
	fs.StringVar(&cfg.OpsAddr, "ops-addr", cfg.OpsAddr, "Local ops probes listen address")
	fs.StringVar(&cfg.StorageDir, "storage-dir", cfg.StorageDir, "LocalFS BlobStore root directory")
	quotas := blobstore.DefaultQuotas()
	fs.IntVar(&quotas.MaxSubmissionAttachments, "max-submission-attachments", quotas.MaxSubmissionAttachments, "Maximum number of answer attachments (excluding inline images)")
	fs.Int64Var(&quotas.MaxSubmissionAttachment, "max-submission-attachment-bytes", quotas.MaxSubmissionAttachment, "Maximum bytes per answer attachment or inline image")
	fs.Int64Var(&quotas.MaxSubmissionTotal, "max-submission-total-bytes", quotas.MaxSubmissionTotal, "Maximum total bytes of answer attachments and inline images")
	fs.BoolVar(&cfg.SkipAutoMigrate, "skip-auto-migrate", cfg.SkipAutoMigrate, "Skip database initialization; still check the existing baseline")
	fs.BoolVar(&cfg.LocalInsecureTransport, "local-insecure-transport", cfg.LocalInsecureTransport, "Allow plaintext control-plane gRPC ONLY on loopback/UDS/private network")
	fs.StringVar(&cfg.ControlTLSCertFile, "control-tls-cert", cfg.ControlTLSCertFile, "Control-plane gRPC TLS certificate PEM file")
	fs.StringVar(&cfg.ControlTLSKeyFile, "control-tls-key", cfg.ControlTLSKeyFile, "Control-plane gRPC TLS private key PEM file")
	fs.StringVar(&cfg.ControlTLSClientCAFile, "control-tls-client-ca", cfg.ControlTLSClientCAFile, "Optional client CA PEM file to require mTLS for Judge Nodes")
	fs.StringVar(&cfg.BootstrapEnrollmentToken, "bootstrap-enrollment-token", cfg.BootstrapEnrollmentToken, "Optional one-time first-start bootstrap Enrollment Token")
	fs.StringVar(&cfg.BootstrapPluginsDir, "bootstrap-plugins-dir", cfg.BootstrapPluginsDir, "Optional directory scanned on startup to idempotently bootstrap built-in and packaged Plugin Manifests and web/ assets")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if quotas.MaxSubmissionAttachments <= 0 || quotas.MaxSubmissionAttachment <= 0 || quotas.MaxSubmissionTotal <= 0 {
		return errors.New("answer file limits must be positive")
	}
	panel, err := app.NewPanel(cfg, app.WithBlobQuotas(quotas))
	if err != nil {
		return err
	}
	if err := panel.Start(ctx); err != nil {
		return err
	}

	slog.Info("simulsys-panel started",
		"http_addr", panel.HTTPAddr(),
		"control_addr", panel.ControlAddr(),
		"ops_addr", panel.OpsAddr(),
	)
	if onStarted != nil {
		onStarted(panel.OpsAddr())
	}

	select {
	case <-panel.Done():
	case <-ctx.Done():
		slog.Info("simulsys-panel shutting down gracefully")
	}

	shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return panel.Shutdown(shutCtx)
}

func runMigrate(ctx context.Context, args []string) error {
	cfg := config.LoadPanelConfigFromEnv()

	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.StringVar(&cfg.DatabaseURL, "database-url", cfg.DatabaseURL, "PostgreSQL 16+ connection string")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		return errors.New("migrate: --database-url or DATABASE_URL is required")
	}

	applied, err := migrations.RunWithLock(ctx, cfg.DatabaseURL, clock.NewReal())
	if err != nil {
		return err
	}
	slog.Info("migrations completed", "applied", applied)
	return nil
}

func runBootstrapAdmin(ctx context.Context, args []string) error {
	cfg := config.LoadPanelConfigFromEnv()

	fs := flag.NewFlagSet("bootstrap-admin", flag.ContinueOnError)
	fs.StringVar(&cfg.DatabaseURL, "database-url", cfg.DatabaseURL, "PostgreSQL 16+ connection string")
	fs.StringVar(&cfg.BootstrapAdmin.Username, "username", cfg.BootstrapAdmin.Username, "Admin username")
	fs.StringVar(&cfg.BootstrapAdmin.Email, "email", cfg.BootstrapAdmin.Email, "Admin email")
	fs.StringVar(&cfg.BootstrapAdmin.DisplayName, "display-name", cfg.BootstrapAdmin.DisplayName, "Admin display name")
	fs.StringVar(&cfg.BootstrapAdmin.Password, "password", cfg.BootstrapAdmin.Password, "Admin password")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		return errors.New("bootstrap-admin: --database-url or DATABASE_URL is required")
	}
	if !cfg.BootstrapAdmin.Enabled() {
		return errors.New("bootstrap-admin: --username and --password are required")
	}

	lock, err := store.AcquireAdvisoryLock(ctx, cfg.DatabaseURL, store.MigrationLockKey)
	if err != nil {
		return err
	}
	defer lock.Release(ctx)

	pool, err := store.OpenPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	clk := clock.NewReal()
	if _, err := migrations.Run(ctx, pool, clk); err != nil {
		return fmt.Errorf("bootstrap-admin migrations: %w", err)
	}

	authSvc := auth.NewService(pool, nil, clk, cfg.SessionTTL, cfg.SessionDebounce)
	created, err := authSvc.BootstrapFirstAdmin(ctx, cfg.BootstrapAdmin)
	if err != nil {
		return err
	}
	slog.Info("bootstrap-admin completed", "created", created)
	return nil
}

func runRebuildDatasets(ctx context.Context, args []string) error {
	cfg := config.LoadPanelConfigFromEnv()

	fs := flag.NewFlagSet("rebuild-datasets", flag.ContinueOnError)
	fs.StringVar(&cfg.DatabaseURL, "database-url", cfg.DatabaseURL, "PostgreSQL 16+ connection string")
	fs.StringVar(&cfg.StorageDir, "storage-dir", cfg.StorageDir, "LocalFS BlobStore root directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		return errors.New("rebuild-datasets: --database-url or DATABASE_URL is required")
	}

	pool, err := store.OpenPool(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := migrations.VerifyExisting(ctx, pool); err != nil {
		return fmt.Errorf("rebuild-datasets: %w", err)
	}
	lfs, err := blobstore.NewLocalFS(cfg.StorageDir)
	if err != nil {
		return fmt.Errorf("rebuild-datasets init localfs: %w", err)
	}
	svc := blobstore.NewService(pool, lfs, clock.NewReal(), blobstore.DefaultQuotas())
	rebuilt, err := svc.RebuildDatasets(ctx)
	if err != nil {
		return fmt.Errorf("rebuild-datasets: %w", err)
	}
	slog.Info("rebuild-datasets completed", "rebuilt", rebuilt, "storage_dir", lfs.RootDir())
	return nil
}

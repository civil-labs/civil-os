// job-runner runs civil-os batch jobs: it claims queued operations from
// jobs.operations, runs them, and schedules periodic kinds
// (docs/archive/batch-jobs/spec.md).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1/modelingv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1/operationsv1connect"
	"github.com/civil-labs/civil-os/internal/health"
	"github.com/civil-labs/civil-os/internal/jobs"
	"github.com/civil-labs/civil-os/internal/modelingdatasets"
	"github.com/civil-labs/civil-os/internal/modelingruns"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

func main() {
	logLevel := new(slog.LevelVar)
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	if err := start(logger, logLevel); err != nil {
		logger.Error("job-runner stopped with an error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("teardown complete. exiting.")
}

// start loads the configuration and registers the kinds, then runs until
// SIGINT or SIGTERM.
func start(logger *slog.Logger, logLevel *slog.LevelVar) error {
	env := envconfig.FromOS()
	config, err := LoadConfig(env)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	logLevel.Set(config.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store, err := openStore(ctx, env)
	if err != nil {
		return fmt.Errorf("failed to open object storage: %w", err)
	}
	defer store.Close()
	registry, err := newRegistry(config, store)
	if err != nil {
		return err
	}
	workers, err := LoadWorkers(env, registry.Modules())
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	logger.Info("service initialized",
		slog.Int("port", int(config.Port)),
		slog.String("log_level", config.LogLevel.String()),
		slog.Any("workers", workers),
	)

	return run(ctx, config, registry, store, workers, logger)
}

// openStore opens the bucket of every purpose job-runner's kinds use.
func openStore(ctx context.Context, env envconfig.Env) (*objectstore.Store, error) {
	var purposes objectstore.Registry
	for _, p := range []objectstore.Purpose{modelingdatasets.Purpose, modelingruns.Purpose} {
		if err := purposes.Register(p); err != nil {
			return nil, err
		}
	}
	return objectstore.OpenAll(ctx, env, service, &purposes)
}

// newRegistry registers every module's job kinds.
func newRegistry(config *Config, store *objectstore.Store) (*jobs.Registry, error) {
	r := jobs.NewRegistry()
	for _, k := range []jobs.Kind{
		retentionKind(config.Retention, config.RetentionInterval, retentionBatch),
		modelingDatasetKind(store),
		modelingRunKind(store),
	} {
		if err := r.Register(k); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// run serves health and runs the jobs until ctx ends, then stops serving
// and claiming and gives running jobs the shutdown grace.
func run(ctx context.Context, config *Config, registry *jobs.Registry, store *objectstore.Store, workers map[string]int, logger *slog.Logger) error {
	poolConfig, err := pgxpool.ParseConfig("")
	if err != nil {
		return err
	}
	poolConfig.ConnConfig.Host = config.DatabaseHost
	poolConfig.ConnConfig.Port = config.DatabasePort
	poolConfig.ConnConfig.User = config.DatabaseUsername
	poolConfig.ConnConfig.Password = config.DatabasePassword
	poolConfig.ConnConfig.Database = config.DatabaseName
	poolConfig.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
	poolConfig.ConnConfig.TLSConfig = nil
	poolConfig.MaxConns = poolSize(poolConfig.MaxConns, workers)
	db, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return fmt.Errorf("failed to initialize database pool: %w", err)
	}
	defer func() {
		logger.Info("closing database connections...")
		db.Close()
	}()

	datasetKind, ok := registry.Kind(modelingDatasetKindName)
	if !ok {
		return fmt.Errorf("job kind %s isn't registered", modelingDatasetKindName)
	}
	runKind, ok := registry.Kind(modelingRunKindName)
	if !ok {
		return fmt.Errorf("job kind %s isn't registered", modelingRunKindName)
	}

	dbHealth := health.NewDatabase(poolConfig.ConnConfig)
	defer dbHealth.Close()
	// Ready from when the database first answers until shutdown starts.
	var started atomic.Bool
	ready := func(pingCtx context.Context) error {
		switch {
		case ctx.Err() != nil:
			return errors.New("shutting down")
		case !started.Load():
			return errors.New("waiting for the database")
		}
		return dbHealth.Ping(pingCtx)
	}

	mux := http.NewServeMux()
	mux.Handle(operationsv1connect.NewOperationsJobServiceHandler(&OperationServer{db: db, logger: logger}))
	mux.Handle(modelingv1connect.NewModelingDatasetsJobServiceHandler(
		&ModelingDatasetServer{db: db, kind: datasetKind, logger: logger}))
	mux.Handle(modelingv1connect.NewModelingRunsJobServiceHandler(
		&ModelingRunServer{db: db, store: store, kind: runKind, logger: logger}))
	health.New(ready, logger, operationsv1connect.OperationsJobServiceName,
		modelingv1connect.ModelingDatasetsJobServiceName,
		modelingv1connect.ModelingRunsJobServiceName).Register(mux)
	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	httpSrv := http.Server{Addr: fmt.Sprintf(":%d", config.Port), Handler: mux, Protocols: p}
	serverErr := make(chan error, 1)
	go func() {
		logger.Info("starting connect server", slog.Int("port", int(config.Port)))
		serverErr <- httpSrv.ListenAndServe()
	}()

	// Serving, and running jobs, wait for the database.
	if err := waitForDatabase(ctx, db, logger); err != nil {
		return shutdown(&httpSrv, nil, logger)
	}
	started.Store(true)

	runnerCtx, stopRunner := context.WithCancel(context.Background())
	defer stopRunner()
	runnerDone := make(chan struct{})
	runner := jobs.NewRunner(jobs.Config{
		DB: db, Registry: registry, Workers: workers, ShutdownGrace: config.ShutdownGrace,
		Timings: jobs.DefaultTimings(), Logger: logger,
	})
	go func() { defer close(runnerDone); runner.Run(runnerCtx) }()

	select {
	case err := <-serverErr:
		stopRunner()
		<-runnerDone
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("server crashed: %w", err)
		}
		return nil
	case <-ctx.Done():
		logger.Info("received shutdown signal")
		stopRunner()
		return shutdown(&httpSrv, runnerDone, logger)
	}
}

// spareConns are the connections left when every worker holds one: for
// lease renewals, the scheduler and the RPCs.
const spareConns = 4

// poolSize is the most connections the pool may open: pgx's default, or
// enough for every worker to hold one for its whole job, as an export does,
// with some to spare. Without them a busy pool would hold up lease renewals,
// and running jobs would lose their leases.
func poolSize(defaultSize int32, workers map[string]int) int32 {
	n := int32(spareConns)
	for _, w := range workers {
		n += int32(w)
	}
	return max(defaultSize, n)
}

// waitForDatabase pings until the database answers or ctx ends.
func waitForDatabase(ctx context.Context, db *pgxpool.Pool, logger *slog.Logger) error {
	for {
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := db.Ping(pingCtx)
		cancel()
		if err == nil {
			logger.Info("ping test to PostgreSQL/PostGIS succeeded")
			return nil
		}
		logger.Warn("could not ping database", slog.Any("error", err))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// shutdown waits for the runner, if one started, then stops the server.
func shutdown(srv *http.Server, runnerDone <-chan struct{}, logger *slog.Logger) error {
	if runnerDone != nil {
		<-runnerDone
		logger.Info("job workers stopped")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("HTTP graceful shutdown failed: %w", err)
	}
	return nil
}

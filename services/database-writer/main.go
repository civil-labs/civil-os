package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/health"

	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1/affordancesv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/improvements/v1/improvementsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1/landusesv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1/neighborhoodsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1/partiesv1connect"
)

func main() {
	// Log at INFO until the configured level is known; a LevelVar lets the
	// level change without rebuilding the logger.
	logLevel := new(slog.LevelVar)
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	config, err := LoadConfig(envconfig.FromOS())
	if err != nil {
		logger.Error("failed to load config", slog.Any("error", err))
		os.Exit(1)
	}
	logLevel.Set(config.LogLevel)

	logger.Info("service initialized",
		slog.Int("grpc_port", int(config.Port)),
		slog.String("log_level", config.LogLevel.String()),
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, config, logger); err != nil {
		logger.Error("writer stopped with an error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("teardown complete. exiting.")
}

// run connects to the database and serves until ctx is cancelled
// (SIGINT/SIGTERM), then shuts down gracefully and closes the pool.
func run(ctx context.Context, config *Config, logger *slog.Logger) error {
	dbPoolConfig, err := BuildPoolConfig(config)
	if err != nil {
		return fmt.Errorf("invalid database configuration: %w", err)
	}
	dbPool, err := pgxpool.NewWithConfig(ctx, dbPoolConfig)
	if err != nil {
		return fmt.Errorf("failed to initialize database pool: %w", err)
	}
	defer func() {
		logger.Info("closing database connections...")
		dbPool.Close()
	}()

	// Quick connection test
	pingCtx, cancelPing := context.WithTimeout(ctx, 2*time.Second)
	defer cancelPing()
	if err := dbPool.Ping(pingCtx); err != nil {
		logger.Warn("could not ping database", slog.Any("error", err))
	} else {
		logger.Info("ping test to PostgreSQL/PostGIS succeeded")
	}

	dbHealth := health.NewDatabase(dbPoolConfig.ConnConfig)
	defer dbHealth.Close()
	mux := newHandler(dbPool, logger)
	health.New(dbHealth.Ping, logger, services...).Register(mux)

	p := new(http.Protocols)
	p.SetHTTP1(true)
	p.SetUnencryptedHTTP2(true)
	httpSrv := http.Server{
		Addr:      fmt.Sprintf(":%d", config.Port),
		Handler:   mux,
		Protocols: p,
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("starting connect server", slog.Int("port", int(config.Port)))
		serverErr <- httpSrv.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("server crashed: %w", err)
		}
		return nil
	case <-ctx.Done():
		logger.Info("received shutdown signal")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("HTTP graceful shutdown failed: %w", err)
		}
		return nil
	}
}

// services are the gRPC services newHandler serves, for
// grpc.health.v1.Health to report on.
var services = []string{
	parcelsv1connect.ParcelsWriteServiceName,
	addressesv1connect.AddressesWriteServiceName,
	landusesv1connect.LandUsesWriteServiceName,
	improvementsv1connect.ImprovementsWriteServiceName,
	affordancesv1connect.AffordancesWriteServiceName,
	partiesv1connect.PartiesWriteServiceName,
	neighborhoodsv1connect.NeighborhoodsWriteServiceName,
}

// newHandler builds the service's Connect handlers. run adds the health checks.
func newHandler(pool *pgxpool.Pool, logger *slog.Logger) *http.ServeMux {
	srv := &ParcelServer{
		db:     pool,
		logger: logger,
	}
	mux := http.NewServeMux()

	path, handler := parcelsv1connect.NewParcelsWriteServiceHandler(srv)
	mux.Handle(path, handler)
	path, handler = addressesv1connect.NewAddressesWriteServiceHandler(&AddressServer{db: pool, logger: logger})
	mux.Handle(path, handler)
	path, handler = landusesv1connect.NewLandUsesWriteServiceHandler(&LandUseServer{db: pool, logger: logger})
	mux.Handle(path, handler)
	path, handler = improvementsv1connect.NewImprovementsWriteServiceHandler(&ImprovementServer{db: pool, logger: logger})
	mux.Handle(path, handler)
	path, handler = affordancesv1connect.NewAffordancesWriteServiceHandler(&AffordanceServer{db: pool, logger: logger})
	mux.Handle(path, handler)
	path, handler = partiesv1connect.NewPartiesWriteServiceHandler(&PartyServer{db: pool, logger: logger})
	mux.Handle(path, handler)
	path, handler = neighborhoodsv1connect.NewNeighborhoodsWriteServiceHandler(&NeighborhoodServer{db: pool, logger: logger})
	mux.Handle(path, handler)

	return mux
}

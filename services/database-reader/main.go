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
	"github.com/civil-labs/civil-os/internal/modelingdatasets"
	"github.com/civil-labs/civil-os/internal/modelingruns"
	"github.com/civil-labs/civil-os/internal/objectstore"

	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1/affordancesv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/improvements/v1/improvementsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1/landusesv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1/modelingv1connect"
	meshneighborhoodsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1/neighborhoodsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1/operationsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1/partiesv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/transfers/v1/transfersv1connect"
	meshvaluationsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/valuations/v1/valuationsv1connect"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/zoning/v1/zoningv1connect"
)

type APIServer struct {
	db *pgxpool.Pool
	// store signs the downloads of dataset files.
	store  *objectstore.Store
	logger *slog.Logger
	// searchCap is the most hits SearchParcelsAddresses returns across
	// all pages.
	searchCap int
}

// handlerOption changes the server newHandler builds. Only tests use one.
type handlerOption func(*APIServer)

// withSearchCap lowers the search hit cap, so a test can reach it with the
// fixtures.
func withSearchCap(n int) handlerOption {
	return func(s *APIServer) { s.searchCap = n }
}

func main() {
	// Log at INFO until the configured level is known; a LevelVar lets the
	// level change without rebuilding the logger.
	logLevel := new(slog.LevelVar)
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel}))
	slog.SetDefault(logger)

	env := envconfig.FromOS()
	config, err := LoadConfig(env)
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

	store, err := openStore(ctx, env)
	if err != nil {
		logger.Error("failed to open object storage", slog.Any("error", err))
		os.Exit(1)
	}
	defer store.Close()

	if err := run(ctx, config, store, logger); err != nil {
		logger.Error("reader stopped with an error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("teardown complete. exiting.")
}

// openStore opens the bucket of every purpose whose downloads the reader
// signs.
func openStore(ctx context.Context, env envconfig.Env) (*objectstore.Store, error) {
	var purposes objectstore.Registry
	for _, p := range []objectstore.Purpose{modelingdatasets.Purpose, modelingruns.Purpose} {
		if err := purposes.Register(p); err != nil {
			return nil, err
		}
	}
	return objectstore.OpenAll(ctx, env, service, &purposes)
}

// run connects to the database and serves until ctx is cancelled
// (SIGINT/SIGTERM), then shuts down gracefully and closes the pool.
func run(ctx context.Context, config *Config, store *objectstore.Store, logger *slog.Logger) error {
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
	mux := newHandler(dbPool, store, logger)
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
	parcelsv1connect.ParcelsReadServiceName,
	improvementsv1connect.ImprovementsReadServiceName,
	landusesv1connect.LandUsesReadServiceName,
	zoningv1connect.ZoningReadServiceName,
	meshvaluationsv1connect.ValuationsReadServiceName,
	meshneighborhoodsv1connect.NeighborhoodsReadServiceName,
	transfersv1connect.RealPropertyTransfersReadServiceName,
	partiesv1connect.PartiesReadServiceName,
	addressesv1connect.AddressesReadServiceName,
	affordancesv1connect.AffordancesReadServiceName,
	operationsv1connect.OperationsReadServiceName,
	modelingv1connect.ModelingDatasetsReadServiceName,
	modelingv1connect.ModelingRunsReadServiceName,
}

// newHandler builds the service's Connect handlers. run adds the health checks.
func newHandler(pool *pgxpool.Pool, store *objectstore.Store, logger *slog.Logger, opts ...handlerOption) *http.ServeMux {
	srv := &APIServer{
		db:        pool,
		store:     store,
		logger:    logger,
		searchCap: defaultSearchCap,
	}
	for _, opt := range opts {
		opt(srv)
	}
	mux := http.NewServeMux()

	path, handler := parcelsv1connect.NewParcelsReadServiceHandler(srv)
	mux.Handle(path, handler)

	path2, handler2 := improvementsv1connect.NewImprovementsReadServiceHandler(srv)
	mux.Handle(path2, handler2)

	path3, handler3 := landusesv1connect.NewLandUsesReadServiceHandler(srv)
	mux.Handle(path3, handler3)

	path4, handler4 := zoningv1connect.NewZoningReadServiceHandler(srv)
	mux.Handle(path4, handler4)

	path5, handler5 := meshvaluationsv1connect.NewValuationsReadServiceHandler(srv)
	mux.Handle(path5, handler5)

	path6, handler6 := meshneighborhoodsv1connect.NewNeighborhoodsReadServiceHandler(srv)
	mux.Handle(path6, handler6)

	path7, handler7 := transfersv1connect.NewRealPropertyTransfersReadServiceHandler(srv)
	mux.Handle(path7, handler7)

	path8, handler8 := partiesv1connect.NewPartiesReadServiceHandler(srv)
	mux.Handle(path8, handler8)

	path9, handler9 := addressesv1connect.NewAddressesReadServiceHandler(srv)
	mux.Handle(path9, handler9)

	path10, handler10 := affordancesv1connect.NewAffordancesReadServiceHandler(srv)
	mux.Handle(path10, handler10)

	path11, handler11 := operationsv1connect.NewOperationsReadServiceHandler(srv)
	mux.Handle(path11, handler11)

	path12, handler12 := modelingv1connect.NewModelingDatasetsReadServiceHandler(srv)
	mux.Handle(path12, handler12)

	path13, handler13 := modelingv1connect.NewModelingRunsReadServiceHandler(srv)
	mux.Handle(path13, handler13)

	return mux
}

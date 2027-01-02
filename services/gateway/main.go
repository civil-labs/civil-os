package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	publicaddressesv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1/addressesv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/affordances/v1/affordancesv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/improvements/v1/improvementsv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/instance/v1/instancev1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/landuses/v1/landusesv1connect"
	publicmodelingv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1/modelingv1connect"
	publicneighborhoodsv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1/neighborhoodsv1connect"
	publicoperationsv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1/operationsv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/parcels/v1/parcelsv1connect"
	publicpartiesv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1/partiesv1connect"
	publictransfersv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/transfers/v1/transfersv1connect"
	publicvaluationsv1connect "github.com/civil-labs/civil-os/api/gen/go/civil/public/valuations/v1/valuationsv1connect"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/zoning/v1/zoningv1connect"

	meshaddressesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	meshaffordancesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1/affordancesv1connect"
	meshimprovementsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/improvements/v1/improvementsv1connect"
	meshlandusesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1/landusesv1connect"
	meshmodelingv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1/modelingv1connect"
	meshneighborhoodsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1/neighborhoodsv1connect"
	meshoperationsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1/operationsv1connect"
	meshparcelsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1/parcelsv1connect"
	meshpartiesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1/partiesv1connect"
	meshtransfersv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/transfers/v1/transfersv1connect"
	meshvaluationsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/valuations/v1/valuationsv1connect"
	meshzoningv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/zoning/v1/zoningv1connect"

	"github.com/civil-labs/civil-os/internal/envconfig"
	"github.com/civil-labs/civil-os/internal/health"

	"connectrpc.com/connect"
	"connectrpc.com/validate"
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
	logger.Info("log level set", slog.String("log_level", config.LogLevel.String()))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, config, logger); err != nil {
		logger.Error("gateway stopped with an error", slog.Any("error", err))
		os.Exit(1)
	}
	logger.Info("teardown complete. exiting.")
}

// run serves the gateway until ctx is cancelled (SIGINT/SIGTERM), then shuts
// down gracefully.
func run(ctx context.Context, config *Config, logger *slog.Logger) error {
	handler, err := newHandler(ctx, config, logger)
	if err != nil {
		return err
	}

	p := new(http.Protocols)
	p.SetHTTP1(true)
	// Use h2c so we can serve HTTP/2 without TLS.
	p.SetUnencryptedHTTP2(true)
	httpSrv := http.Server{
		Addr:      fmt.Sprintf(":%d", config.Port),
		Handler:   handler,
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

// newHandler builds the gateway's HTTP handler: public Connect services backed
// by the mesh, the tile proxy, and health checks. It loads the authorization
// policy first, and fails if it can't; a policy directory is watched until ctx
// ends.
func newHandler(ctx context.Context, config *Config, logger *slog.Logger) (http.Handler, error) {
	authorizer, err := NewAuthorizer(ctx, config.PolicyDir, logger)
	if err != nil {
		return nil, err
	}
	logger.Info("Starting proxy", slog.Any("address", config.TileServerHost))

	// Create the Reverse Proxy for the Tile Server with a custom Director
	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {

			originalHost := req.Host

			if originalHost == "" {
				originalHost = req.URL.Host // Fallback
			}

			// Rewrite the request to target the tile server
			req.URL.Scheme = "http"
			req.URL.Host = config.TileServerHost

			// Update the Host header so the tile server accepts it
			req.Host = config.TileServerHost

			// The tile server doesn't use the caller's credentials, so they
			// don't travel any further than the gateway.
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")

			// TELL THE BACKEND THE TRUTH
			// "The real host"
			req.Header.Set("X-Forwarded-Host", originalHost)

			// "The user is using HTTPS (even if we are talking HTTP right now)"
			req.Header.Set("X-Forwarded-Proto", "https")

			// The user's real IP (Optional but good for logs)
			// Safely extract JUST the IP address, dropping the ephemeral port
			ip, _, err := net.SplitHostPort(req.RemoteAddr)
			if err == nil {
				req.Header.Set("X-Real-IP", ip)
			} else {
				// Fallback if RemoteAddr was somehow just an IP without a port
				req.Header.Set("X-Real-IP", req.RemoteAddr)
			}

		},

		// This is needed to strip off any conflicting header details that the Tile Server attaches
		ModifyResponse: func(r *http.Response) error {

			// The Middleware already set these headers.
			// We MUST delete any versions sent by the backend to avoid the "Multiple Values" error.
			r.Header.Del("Access-Control-Allow-Origin")
			r.Header.Del("Access-Control-Allow-Methods")
			r.Header.Del("Access-Control-Allow-Headers")

			return nil
		},
	}

	auth, err := RequireAuth(AuthConfig{
		AuthServer:            config.AuthServer,
		IDPHost:               config.IDPHost,
		Audience:              config.Audience,
		AllowedClientIDs:      config.AllowedClientsIds,
		RequireJWTAccessToken: config.RequireJWTAccessToken,
	}, logger)
	if err != nil {
		return nil, fmt.Errorf("failed to set up authentication: %w", err)
	}

	dbReaderAddress := "http://" + config.DBReaderHost

	meshClient := meshparcelsv1connect.NewParcelsReadServiceClient(
		http.DefaultClient,
		dbReaderAddress, // The Envoy-routable address for the db-reader service
	)

	meshImprovementsClient := meshimprovementsv1connect.NewImprovementsReadServiceClient(
		http.DefaultClient,
		dbReaderAddress,
	)

	meshLandUsesClient := meshlandusesv1connect.NewLandUsesReadServiceClient(
		http.DefaultClient,
		dbReaderAddress,
	)

	meshZoningClient := meshzoningv1connect.NewZoningReadServiceClient(
		http.DefaultClient,
		dbReaderAddress,
	)

	meshValuationsClient := meshvaluationsv1connect.NewValuationsReadServiceClient(
		http.DefaultClient,
		dbReaderAddress,
	)

	meshNeighborhoodsClient := meshneighborhoodsv1connect.NewNeighborhoodsReadServiceClient(
		http.DefaultClient,
		dbReaderAddress,
	)

	meshTransfersClient := meshtransfersv1connect.NewRealPropertyTransfersReadServiceClient(
		http.DefaultClient,
		dbReaderAddress,
	)

	mux := http.NewServeMux()

	// Every authenticated RPC is authorized first, before validation, so a
	// denied caller learns nothing from validation errors.
	authed := connect.WithInterceptors(authorizer.Interceptor(), validate.NewInterceptor())

	parcelsServer := &ParcelServer{
		dbReaderClient: meshClient,
		logger:         logger,
	}

	// Writes are optional: without a writer host, every write RPC returns Unavailable.
	if config.DBWriterHost != "" {
		parcelsServer.dbWriterClient = meshparcelsv1connect.NewParcelsWriteServiceClient(
			http.DefaultClient,
			"http://"+config.DBWriterHost,
		)
		logger.Info("parcel writes enabled", slog.String("writer_host", config.DBWriterHost))
	} else {
		logger.Info("parcel writes disabled: CIVIL_OS_GATEWAY_WRITER_HOST is not set")
	}

	parcelsPath, parcelsHandler := parcelsv1connect.NewParcelsServiceHandler(
		parcelsServer,
		authed,
	)

	mux.Handle(parcelsPath, CORSMiddleware(auth(parcelsHandler), logger))

	instanceServer := &InstanceServer{
		config: *config,
		logger: logger,
	}

	instancePath, instanceHandler := instancev1connect.NewInstanceServiceHandler(
		instanceServer,
		// Not authorized: it's public, and served without authentication.
		connect.WithInterceptors(validate.NewInterceptor()),
	)

	mux.Handle(instancePath, CORSMiddleware(instanceHandler, logger))

	improvementsServer := &ImprovementServer{
		dbReaderClient: meshImprovementsClient,
		logger:         logger,
	}
	// Improvement type writes are optional too: without a writer host they return Unavailable.
	if config.DBWriterHost != "" {
		improvementsServer.dbWriterClient = meshimprovementsv1connect.NewImprovementsWriteServiceClient(
			http.DefaultClient,
			"http://"+config.DBWriterHost,
		)
	}

	improvementsPath, improvementsHandler := improvementsv1connect.NewImprovementsServiceHandler(
		improvementsServer,
		authed,
	)

	mux.Handle(improvementsPath, CORSMiddleware(auth(improvementsHandler), logger))

	landUsesServer := &LandUseServer{
		dbReaderClient: meshLandUsesClient,
		logger:         logger,
	}
	// Land use writes are optional too: without a writer host they return Unavailable.
	if config.DBWriterHost != "" {
		landUsesServer.dbWriterClient = meshlandusesv1connect.NewLandUsesWriteServiceClient(
			http.DefaultClient,
			"http://"+config.DBWriterHost,
		)
	}

	landUsesPath, landUsesHandler := landusesv1connect.NewLandUsesServiceHandler(
		landUsesServer,
		authed,
	)

	mux.Handle(landUsesPath, CORSMiddleware(auth(landUsesHandler), logger))

	affordancesServer := &AffordanceServer{
		dbReaderClient: meshaffordancesv1connect.NewAffordancesReadServiceClient(
			http.DefaultClient,
			dbReaderAddress,
		),
		logger: logger,
	}
	// Affordance type writes are optional too: without a writer host they
	// return Unavailable.
	if config.DBWriterHost != "" {
		affordancesServer.dbWriterClient = meshaffordancesv1connect.NewAffordancesWriteServiceClient(
			http.DefaultClient,
			"http://"+config.DBWriterHost,
		)
	}

	affordancesPath, affordancesHandler := affordancesv1connect.NewAffordancesServiceHandler(
		affordancesServer,
		authed,
	)

	mux.Handle(affordancesPath, CORSMiddleware(auth(affordancesHandler), logger))

	zoningServer := &ZoningServer{
		dbReaderClient: meshZoningClient,
		logger:         logger,
	}

	zoningPath, zoningHandler := zoningv1connect.NewZoningServiceHandler(
		zoningServer,
		authed,
	)

	mux.Handle(zoningPath, CORSMiddleware(auth(zoningHandler), logger))

	valuationsServer := &ValuationServer{
		dbReaderClient: meshValuationsClient,
		logger:         logger,
	}

	valuationsPath, valuationsHandler := publicvaluationsv1connect.NewValuationsServiceHandler(
		valuationsServer,
		authed,
	)

	mux.Handle(valuationsPath, CORSMiddleware(auth(valuationsHandler), logger))

	neighborhoodsServer := &NeighborhoodServer{
		dbReaderClient: meshNeighborhoodsClient,
		logger:         logger,
	}
	// Neighborhood writes are optional too: without a writer host they
	// return Unavailable.
	if config.DBWriterHost != "" {
		neighborhoodsServer.dbWriterClient = meshneighborhoodsv1connect.NewNeighborhoodsWriteServiceClient(
			http.DefaultClient,
			"http://"+config.DBWriterHost,
		)
	}

	neighborhoodsPath, neighborhoodsHandler := publicneighborhoodsv1connect.NewNeighborhoodsServiceHandler(
		neighborhoodsServer,
		authed,
	)

	mux.Handle(neighborhoodsPath, CORSMiddleware(auth(neighborhoodsHandler), logger))

	transfersServer := &TransferServer{
		dbReaderClient: meshTransfersClient,
		logger:         logger,
	}

	transfersPath, transfersHandler := publictransfersv1connect.NewRealPropertyTransfersServiceHandler(
		transfersServer,
		authed,
	)

	mux.Handle(transfersPath, CORSMiddleware(auth(transfersHandler), logger))

	addressesServer := &AddressServer{
		dbReaderClient: meshaddressesv1connect.NewAddressesReadServiceClient(http.DefaultClient, dbReaderAddress),
		logger:         logger,
	}
	// Address writes are optional too: without a writer host they return Unavailable.
	if config.DBWriterHost != "" {
		addressesServer.dbWriterClient = meshaddressesv1connect.NewAddressesWriteServiceClient(
			http.DefaultClient,
			"http://"+config.DBWriterHost,
		)
	}
	addressesPath, addressesHandler := publicaddressesv1connect.NewAddressesServiceHandler(
		addressesServer,
		authed,
	)
	mux.Handle(addressesPath, CORSMiddleware(auth(addressesHandler), logger))

	partiesServer := &PartyServer{
		dbReaderClient: meshpartiesv1connect.NewPartiesReadServiceClient(http.DefaultClient, dbReaderAddress),
		logger:         logger,
	}
	// Party writes are optional too: without a writer host they return
	// Unavailable.
	if config.DBWriterHost != "" {
		partiesServer.dbWriterClient = meshpartiesv1connect.NewPartiesWriteServiceClient(
			http.DefaultClient,
			"http://"+config.DBWriterHost,
		)
	}
	partiesPath, partiesHandler := publicpartiesv1connect.NewPartiesServiceHandler(
		partiesServer,
		authed,
	)
	mux.Handle(partiesPath, CORSMiddleware(auth(partiesHandler), logger))

	operationsServer := &OperationServer{
		dbReaderClient: meshoperationsv1connect.NewOperationsReadServiceClient(http.DefaultClient, dbReaderAddress),
		logger:         logger,
	}
	modelingDatasetsServer := &ModelingDatasetServer{
		dbReaderClient: meshmodelingv1connect.NewModelingDatasetsReadServiceClient(http.DefaultClient, dbReaderAddress),
		operations:     operationsServer,
		logger:         logger,
	}
	modelingRunsServer := &ModelingRunServer{
		dbReaderClient: meshmodelingv1connect.NewModelingRunsReadServiceClient(http.DefaultClient, dbReaderAddress),
		operations:     operationsServer,
		logger:         logger,
	}
	// Jobs are optional: without a job-runner host, starting or cancelling one
	// returns Unavailable. Reading operations and what they made still works.
	if config.JobRunnerHost != "" {
		operationsServer.jobRunnerClient = meshoperationsv1connect.NewOperationsJobServiceClient(
			http.DefaultClient,
			"http://"+config.JobRunnerHost,
		)
		modelingDatasetsServer.jobRunnerClient = meshmodelingv1connect.NewModelingDatasetsJobServiceClient(
			http.DefaultClient,
			"http://"+config.JobRunnerHost,
		)
		modelingRunsServer.jobRunnerClient = meshmodelingv1connect.NewModelingRunsJobServiceClient(
			http.DefaultClient,
			"http://"+config.JobRunnerHost,
		)
		logger.Info("jobs enabled", slog.String("job_runner_host", config.JobRunnerHost))
	}
	operationsPath, operationsHandler := publicoperationsv1connect.NewOperationsServiceHandler(
		operationsServer,
		authed,
	)
	mux.Handle(operationsPath, CORSMiddleware(auth(operationsHandler), logger))

	modelingDatasetsPath, modelingDatasetsHandler := publicmodelingv1connect.NewModelingDatasetsServiceHandler(
		modelingDatasetsServer,
		authed,
	)
	mux.Handle(modelingDatasetsPath, CORSMiddleware(auth(modelingDatasetsHandler), logger))

	modelingRunsPath, modelingRunsHandler := publicmodelingv1connect.NewModelingRunsServiceHandler(
		modelingRunsServer,
		authed,
	)
	mux.Handle(modelingRunsPath, CORSMiddleware(auth(modelingRunsHandler), logger))

	mux.Handle("/tiles/", CORSMiddleware(auth(authorizer.Tiles(proxy)), logger))

	// No check: the gateway is ready whenever it answers, even if a service
	// behind it is down. It still answers those requests, with Unavailable.
	healthPatterns := health.New(nil, logger, parcelsv1connect.ParcelsServiceName).Register(mux)

	// One log line per request, except health checks.
	return RequestLog(mux, logger, healthPatterns...), nil
}

func CORSMiddleware(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		logger.Debug("CORS middleware activated")

		// 1. ALWAYS set headers (Success, Failure, or Preflight)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "POST, GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", strings.Join([]string{
			"Authorization",
			"Content-Type",
			"Connect-Protocol-Version",
			"Connect-Timeout-Ms",
			"Connect-Accept-Encoding",
			"Connect-Content-Encoding",
			"Grpc-Timeout",
			"X-Grpc-Web",
			"X-User-Agent",
		}, ", "))
		w.Header().Set("Access-Control-Expose-Headers", strings.Join([]string{
			"Connect-Protocol-Version",
			"Connect-Timeout-Ms",
			"Grpc-Status",
			"Grpc-Message",
			"Grpc-Status-Details-Bin",
		}, ", "))
		w.Header().Set("Access-Control-Max-Age", "7200")

		// 2. Handle Preflight
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}

		// 3. Pass to next handler
		next.ServeHTTP(w, r)
	})
}

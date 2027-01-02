// Package health answers a service's health checks: whether it can do its job
// (GET /readyz and grpc.health.v1.Health) and whether its process is answering
// at all (GET /livez). See docs/architecture.md, "Health checks".
package health

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"connectrpc.com/grpchealth"
)

// Timeout is the longest a readiness check may take.
const Timeout = 2 * time.Second

// Checker answers a service's health checks.
type Checker struct {
	check    func(context.Context) error
	logger   *slog.Logger
	services []string

	mu      sync.Mutex
	failing bool
}

// New returns a Checker that is ready while check returns nil, or always if
// check is nil. services are the gRPC services that grpc.health.v1.Health
// knows, besides the server as a whole.
func New(check func(context.Context) error, logger *slog.Logger, services ...string) *Checker {
	return &Checker{check: check, logger: logger, services: services}
}

// Register adds the health endpoints to mux, and returns their patterns.
func (c *Checker) Register(mux *http.ServeMux) []string {
	grpcPath, grpcHandler := grpchealth.NewHandler(c)
	handlers := map[string]http.Handler{
		"GET /readyz": http.HandlerFunc(c.readyz),
		"GET /livez":  http.HandlerFunc(livez),
		grpcPath:      grpcHandler,
	}
	patterns := make([]string, 0, len(handlers))
	for pattern, handler := range handlers {
		mux.Handle(pattern, handler)
		patterns = append(patterns, pattern)
	}
	return patterns
}

// Check implements grpchealth.Checker with the same answer as /readyz.
func (c *Checker) Check(ctx context.Context, req *grpchealth.CheckRequest) (*grpchealth.CheckResponse, error) {
	if req.Service != "" && !slices.Contains(c.services, req.Service) {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	if !c.ready(ctx) {
		return &grpchealth.CheckResponse{Status: grpchealth.StatusNotServing}, nil
	}
	return &grpchealth.CheckResponse{Status: grpchealth.StatusServing}, nil
}

func (c *Checker) readyz(w http.ResponseWriter, r *http.Request) {
	if !c.ready(r.Context()) {
		respond(w, http.StatusServiceUnavailable, "UNAVAILABLE")
		return
	}
	respond(w, http.StatusOK, "OK")
}

// livez depends on nothing outside the process: restarting a service doesn't
// bring its database back.
func livez(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, "OK")
}

func respond(w http.ResponseWriter, code int, status string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`{"status":"` + status + `"}` + "\n"))
}

// ready runs the check, and logs when its answer changes.
func (c *Checker) ready(ctx context.Context) bool {
	if c.check == nil {
		return true
	}
	// A caller that hangs up says nothing about the service, so it doesn't
	// stop the check.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), Timeout)
	defer cancel()
	err := c.check(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	if failing := err != nil; failing != c.failing {
		c.failing = failing
		if failing {
			c.logger.Warn("not ready", slog.Any("error", err))
		} else {
			c.logger.Info("ready again")
		}
	}
	return err == nil
}

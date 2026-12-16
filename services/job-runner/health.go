package main

import (
	"context"
	"net/http"
	"sync/atomic"

	"connectrpc.com/connect"
	"connectrpc.com/grpchealth"
)

// health reports serving once the database has answered a ping, both as
// grpc.health.v1.Health and as GET /health.
type health struct{ serving atomic.Bool }

// Check implements grpchealth.Checker. job-runner serves no named mesh
// service yet, so only the server as a whole ("") is known.
func (h *health) Check(_ context.Context, req *grpchealth.CheckRequest) (*grpchealth.CheckResponse, error) {
	if req.Service != "" {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	if h.serving.Load() {
		return &grpchealth.CheckResponse{Status: grpchealth.StatusServing}, nil
	}
	return &grpchealth.CheckResponse{Status: grpchealth.StatusNotServing}, nil
}

// ServeHTTP answers GET /health: 200 when serving, 503 before.
func (h *health) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	if !h.serving.Load() {
		http.Error(w, "not serving", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

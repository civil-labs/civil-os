package main

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	operationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
	"github.com/civil-labs/civil-os/internal/jobs"
	"github.com/civil-labs/civil-os/internal/tracectx"
)

// OperationServer serves OperationsJobService: cancelling operations.
type OperationServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

func (s *OperationServer) CancelOperation(
	ctx context.Context,
	req *connect.Request[operationsv1.CancelOperationRequest],
) (*connect.Response[operationsv1.CancelOperationResponse], error) {
	logger := s.logger.With(slog.String("rpc", "CancelOperation"), slog.String("operation_id", req.Msg.GetId()),
		slog.String("trace_id", tracectx.FromTraceparent(req.Header().Get("traceparent"))))
	op, err := jobs.Cancel(ctx, s.db, req.Msg.GetId())
	if err == nil {
		var m *operationsv1.Operation
		if m, err = op.Mesh(); err == nil {
			logger.Info("operation cancel requested", slog.String("state", string(op.State)))
			return connect.NewResponse(&operationsv1.CancelOperationResponse{Operation: m}), nil
		}
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return nil, ce
	}
	logger.Error("cancelling an operation", slog.Any("error", err))
	return nil, connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

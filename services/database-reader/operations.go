package main

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	operationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
	paginationv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/pagination/v1"
	"github.com/civil-labs/civil-os/internal/jobs"
)

// GetOperation and ListOperations read jobs.operations
// (docs/archive/batch-jobs/spec.md, Public API).

func (s *APIServer) GetOperation(
	ctx context.Context,
	req *connect.Request[operationsv1.GetOperationRequest],
) (*connect.Response[operationsv1.GetOperationResponse], error) {
	op, err := jobs.Get(ctx, s.db, req.Msg.GetId())
	if err != nil {
		return nil, s.operationsError("GetOperation", err)
	}
	m, err := op.Mesh()
	if err != nil {
		return nil, s.operationsError("GetOperation", err)
	}
	return connect.NewResponse(&operationsv1.GetOperationResponse{Operation: m}), nil
}

func (s *APIServer) ListOperations(
	ctx context.Context,
	req *connect.Request[operationsv1.ListOperationsRequest],
) (*connect.Response[operationsv1.ListOperationsResponse], error) {
	m := req.Msg
	var filter jobs.Filter
	filter.Kind = m.Kind
	if m.State != nil {
		state, ok := jobs.StateFromMesh(m.GetState())
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("state must be a defined state"))
		}
		filter.State = &state
	}

	hash := operationsFilterHash(m)
	var afterID *string
	if m.After != nil {
		last, err := decodeIDCursor(*m.After, hash)
		if err != nil {
			return nil, err
		}
		afterID = &last
	}

	size := pageSize(m.First)
	ops, err := jobs.List(ctx, s.db, filter, afterID, size+1)
	if errors.Is(err, jobs.ErrCursorGone) {
		return nil, connect.NewError(connect.CodeInvalidArgument,
			errors.New("the cursor's operation has been deleted: request a new first page"))
	}
	if err != nil {
		return nil, s.operationsError("ListOperations", err)
	}

	pageInfo := &paginationv1.PageInfo{HasPreviousPage: m.After != nil}
	if len(ops) > size {
		pageInfo.HasNextPage = true
		ops = ops[:size]
	}
	out := make([]*operationsv1.Operation, 0, len(ops))
	for _, op := range ops {
		mo, err := op.Mesh()
		if err != nil {
			return nil, s.operationsError("ListOperations", err)
		}
		out = append(out, mo)
	}
	if len(ops) > 0 {
		start, err := encodeIDCursor(ops[0].ID, hash)
		end := start
		if err == nil && len(ops) > 1 {
			end, err = encodeIDCursor(ops[len(ops)-1].ID, hash)
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeInternal, errors.New("cursor encoding error"))
		}
		pageInfo.StartCursor, pageInfo.EndCursor = &start, &end
	}
	return connect.NewResponse(&operationsv1.ListOperationsResponse{Operations: out, PageInfo: pageInfo}), nil
}

// operationsFilterHash identifies a ListOperations filter: its kind and
// state, each set or not. The page size isn't part of it.
func operationsFilterHash(m *operationsv1.ListOperationsRequest) []byte {
	f := newFilterHasher()
	f.write("ListOperations")
	for _, v := range []*string{m.Kind, stateString(m)} {
		if v == nil {
			f.write("unset")
		} else {
			f.write("set")
			f.write(*v)
		}
	}
	return f.sum()
}

func stateString(m *operationsv1.ListOperationsRequest) *string {
	if m.State == nil {
		return nil
	}
	s := m.GetState().String()
	return &s
}

// operationsError passes a Connect error through, and hides anything else
// as Internal, logging it.
func (s *APIServer) operationsError(rpc string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce
	}
	s.logger.Error(rpc+" failed", slog.Any("error", err))
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

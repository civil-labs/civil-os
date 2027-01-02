package main

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	_ "google.golang.org/genproto/googleapis/rpc/errdetails" // writing an operation's error as JSON needs its details' types
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/anypb"

	publicoperationsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1"
	meshmodelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	meshoperationsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1"
	meshoperationsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/operations/v1/operationsv1connect"
)

// OperationServer serves OperationsService: reads from the database
// reader, cancels to job-runner (docs/archive/batch-jobs/spec.md).
type OperationServer struct {
	dbReaderClient  meshoperationsv1connect.OperationsReadServiceClient
	jobRunnerClient meshoperationsv1connect.OperationsJobServiceClient // nil when job-runner isn't configured
	logger          *slog.Logger
}

// operationResponses maps each kind's mesh response type to its public
// one. A kind with a response adds its mapping here.
var operationResponses = map[protoreflect.FullName]func(*anypb.Any) (*anypb.Any, error){
	(&meshmodelingv1.ModelingDataset{}).ProtoReflect().Descriptor().FullName(): mapModelingDatasetResponse,
	(&meshmodelingv1.ModelingRun{}).ProtoReflect().Descriptor().FullName():     mapModelingRunResponse,
}

func (s *OperationServer) GetOperation(
	ctx context.Context,
	req *connect.Request[publicoperationsv1.GetOperationRequest],
) (*connect.Response[publicoperationsv1.GetOperationResponse], error) {
	s.logger.Debug("received GetOperation request")
	meshRes, err := s.dbReaderClient.GetOperation(ctx, connect.NewRequest(&meshoperationsv1.GetOperationRequest{
		Id: req.Msg.Id,
	}))
	if err != nil {
		s.logger.Error("upstream GetOperation request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicoperationsv1.GetOperationResponse{
		Operation: s.mapOperation(meshRes.Msg.Operation),
	}), nil
}

func (s *OperationServer) ListOperations(
	ctx context.Context,
	req *connect.Request[publicoperationsv1.ListOperationsRequest],
) (*connect.Response[publicoperationsv1.ListOperationsResponse], error) {
	s.logger.Debug("received ListOperations request")
	m := req.Msg
	meshReq := &meshoperationsv1.ListOperationsRequest{Kind: m.Kind, First: pageSize(m.First), After: m.After}
	if m.State != nil {
		state := meshoperationsv1.State(m.GetState())
		meshReq.State = &state
	}
	meshRes, err := s.dbReaderClient.ListOperations(ctx, connect.NewRequest(meshReq))
	if err != nil {
		s.logger.Error("upstream ListOperations request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicoperationsv1.ListOperationsResponse{
		Operations: mapSlice(meshRes.Msg.Operations, s.mapOperation),
		PageInfo:   mapPageInfo(meshRes.Msg.PageInfo),
	}), nil
}

func (s *OperationServer) CancelOperation(
	ctx context.Context,
	req *connect.Request[publicoperationsv1.CancelOperationRequest],
) (*connect.Response[publicoperationsv1.CancelOperationResponse], error) {
	s.logger.Debug("received CancelOperation request")
	if s.jobRunnerClient == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("jobs are not enabled on this instance"))
	}
	meshReq := connect.NewRequest(&meshoperationsv1.CancelOperationRequest{Id: req.Msg.Id})
	if traceparent := req.Header().Get("traceparent"); traceparent != "" {
		meshReq.Header().Set("traceparent", traceparent)
	}
	meshRes, err := s.jobRunnerClient.CancelOperation(ctx, meshReq)
	if err != nil {
		s.logger.Warn("upstream CancelOperation request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicoperationsv1.CancelOperationResponse{
		Operation: s.mapOperation(meshRes.Msg.Operation),
	}), nil
}

func (s *OperationServer) mapOperation(m *meshoperationsv1.Operation) *publicoperationsv1.Operation {
	if m == nil {
		return nil
	}
	p := &publicoperationsv1.Operation{
		Id:              m.GetId(),
		Kind:            m.GetKind(),
		State:           publicoperationsv1.State(m.GetState()),
		Done:            m.GetDone(),
		CreateTime:      m.CreateTime,
		StartTime:       m.StartTime,
		EndTime:         m.EndTime,
		Attempt:         m.GetAttempt(),
		CancelRequested: m.GetCancelRequested(),
	}
	if mp := m.GetProgress(); mp != nil {
		p.Progress = &publicoperationsv1.Progress{Done: mp.GetDone(), Total: mp.Total}
	}
	switch r := m.GetResult().(type) {
	case *meshoperationsv1.Operation_Error:
		p.Result = &publicoperationsv1.Operation_Error{Error: r.Error}
	case *meshoperationsv1.Operation_Response:
		if resp := s.mapResponse(m, r.Response); resp != nil {
			p.Result = &publicoperationsv1.Operation_Response{Response: resp}
		}
	}
	return p
}

// mapResponse maps a mesh response to its kind's public message. One with
// no mapping is left out rather than leak a mesh type, and logged.
func (s *OperationServer) mapResponse(m *meshoperationsv1.Operation, a *anypb.Any) *anypb.Any {
	if a == nil {
		return nil
	}
	mapping, ok := operationResponses[a.MessageName()]
	if !ok {
		s.logger.Error("operation response has no public mapping; leaving it out",
			slog.String("operation_id", m.GetId()), slog.String("kind", m.GetKind()),
			slog.String("type", string(a.MessageName())))
		return nil
	}
	out, err := mapping(a)
	if err != nil {
		s.logger.Error("mapping an operation response", slog.String("operation_id", m.GetId()), slog.Any("error", err))
		return nil
	}
	return out
}

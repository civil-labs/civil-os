package main

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	paginationv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/pagination/v1"
	"github.com/civil-labs/civil-os/internal/modelingruns"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

// Modeling run reads (docs/archive/modeling-runs/spec.md, Public API).

func (s *APIServer) GetModelingRun(
	ctx context.Context,
	req *connect.Request[modelingv1.GetModelingRunRequest],
) (*connect.Response[modelingv1.GetModelingRunResponse], error) {
	r, err := modelingruns.Get(ctx, s.db, req.Msg.GetId())
	if err != nil {
		return nil, s.modelingRunsError("GetModelingRun", err)
	}
	return connect.NewResponse(&modelingv1.GetModelingRunResponse{Run: r}), nil
}

func (s *APIServer) ListModelingRuns(
	ctx context.Context,
	req *connect.Request[modelingv1.ListModelingRunsRequest],
) (*connect.Response[modelingv1.ListModelingRunsResponse], error) {
	const rpc = "ListModelingRuns"
	m := req.Msg
	// A cursor works only with the filters it came from, but an ID may be
	// spelled another way.
	dataset, kind := "", ""
	if m.DatasetId != nil {
		id, err := uuid.Parse(*m.DatasetId)
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("dataset_id must be a UUID"))
		}
		dataset = id.String()
	}
	if m.ValueKind != nil {
		kind = m.ValueKind.String()
	}
	f := newFilterHasher()
	f.write(rpc)
	f.write(dataset)
	f.write(kind)
	hash := f.sum()
	var afterID *string
	if m.After != nil {
		last, err := decodeIDCursor(*m.After, hash)
		if err != nil {
			return nil, err
		}
		afterID = &last
	}

	size := pageSize(m.First)
	runs, err := modelingruns.List(ctx, s.db,
		modelingruns.Filter{DatasetID: m.DatasetId, ValueKind: m.ValueKind}, afterID, size+1)
	if errors.Is(err, modelingruns.ErrCursorGone) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errInvalidCursor)
	}
	if err != nil {
		return nil, s.modelingRunsError(rpc, err)
	}

	pageInfo := &paginationv1.PageInfo{HasPreviousPage: m.After != nil}
	if len(runs) > size {
		pageInfo.HasNextPage = true
		runs = runs[:size]
	}
	if len(runs) > 0 {
		start, err := encodeIDCursor(runs[0].Id, hash)
		if err != nil {
			return nil, s.modelingRunsError(rpc, err)
		}
		end, err := encodeIDCursor(runs[len(runs)-1].Id, hash)
		if err != nil {
			return nil, s.modelingRunsError(rpc, err)
		}
		pageInfo.StartCursor, pageInfo.EndCursor = &start, &end
	}
	return connect.NewResponse(&modelingv1.ListModelingRunsResponse{Runs: runs, PageInfo: pageInfo}), nil
}

func (s *APIServer) GetModelingRunDownloadUrls(
	ctx context.Context,
	req *connect.Request[modelingv1.GetModelingRunDownloadUrlsRequest],
) (*connect.Response[modelingv1.GetModelingRunDownloadUrlsResponse], error) {
	const rpc = "GetModelingRunDownloadUrls"
	files, err := modelingruns.RunFiles(ctx, s.db, req.Msg.GetId(), req.Msg.GetNames())
	if err != nil {
		return nil, s.modelingRunsError(rpc, err)
	}
	res := &modelingv1.GetModelingRunDownloadUrlsResponse{}
	for _, f := range files {
		target, err := s.store.IssueDownload(ctx, s.db, modelingruns.Purpose, f.UploadID,
			modelingruns.DownloadName(modelingruns.FileName(f.Name)))
		if err != nil {
			return nil, s.modelingRunsError(rpc, err)
		}
		res.Downloads = append(res.Downloads, &modelingv1.ModelingRunDownload{
			Name: f.Name, Target: objectstore.DownloadTargetMesh(target),
		})
	}
	return connect.NewResponse(res), nil
}

// modelingRunsError passes a Connect error through, and hides anything else as
// Internal, logging it.
func (s *APIServer) modelingRunsError(rpc string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce
	}
	s.logger.Error(rpc+" failed", slog.Any("error", err))
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

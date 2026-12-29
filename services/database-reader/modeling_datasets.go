package main

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"

	modelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	paginationv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/pagination/v1"
	"github.com/civil-labs/civil-os/internal/modelingdatasets"
	"github.com/civil-labs/civil-os/internal/objectstore"
)

// Modeling dataset reads (docs/archive/modeling-datasets/spec.md, Public API).

func (s *APIServer) GetModelingDataset(
	ctx context.Context,
	req *connect.Request[modelingv1.GetModelingDatasetRequest],
) (*connect.Response[modelingv1.GetModelingDatasetResponse], error) {
	d, err := modelingdatasets.Get(ctx, s.db, req.Msg.GetId())
	if err != nil {
		return nil, s.modelingDatasetsError("GetModelingDataset", err)
	}
	return connect.NewResponse(&modelingv1.GetModelingDatasetResponse{Dataset: d}), nil
}

func (s *APIServer) ListModelingDatasets(
	ctx context.Context,
	req *connect.Request[modelingv1.ListModelingDatasetsRequest],
) (*connect.Response[modelingv1.ListModelingDatasetsResponse], error) {
	m := req.Msg
	f := newFilterHasher()
	f.write("ListModelingDatasets")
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
	datasets, err := modelingdatasets.List(ctx, s.db, afterID, size+1)
	if errors.Is(err, modelingdatasets.ErrCursorGone) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errInvalidCursor)
	}
	if err != nil {
		return nil, s.modelingDatasetsError("ListModelingDatasets", err)
	}

	pageInfo := &paginationv1.PageInfo{HasPreviousPage: m.After != nil}
	if len(datasets) > size {
		pageInfo.HasNextPage = true
		datasets = datasets[:size]
	}
	if len(datasets) > 0 {
		start, err := encodeIDCursor(datasets[0].Id, hash)
		if err != nil {
			return nil, s.modelingDatasetsError("ListModelingDatasets", err)
		}
		end, err := encodeIDCursor(datasets[len(datasets)-1].Id, hash)
		if err != nil {
			return nil, s.modelingDatasetsError("ListModelingDatasets", err)
		}
		pageInfo.StartCursor, pageInfo.EndCursor = &start, &end
	}
	return connect.NewResponse(&modelingv1.ListModelingDatasetsResponse{Datasets: datasets, PageInfo: pageInfo}), nil
}

func (s *APIServer) GetModelingDatasetDownloadUrls(
	ctx context.Context,
	req *connect.Request[modelingv1.GetModelingDatasetDownloadUrlsRequest],
) (*connect.Response[modelingv1.GetModelingDatasetDownloadUrlsResponse], error) {
	const rpc = "GetModelingDatasetDownloadUrls"
	files, err := modelingdatasets.Files(ctx, s.db, req.Msg.GetId(), req.Msg.GetNames())
	if err != nil {
		return nil, s.modelingDatasetsError(rpc, err)
	}
	res := &modelingv1.GetModelingDatasetDownloadUrlsResponse{}
	for _, f := range files {
		target, err := s.store.IssueDownload(ctx, s.db, modelingdatasets.Purpose, f.UploadID, modelingdatasets.DownloadName(f.Name))
		if err != nil {
			return nil, s.modelingDatasetsError(rpc, err)
		}
		res.Downloads = append(res.Downloads, &modelingv1.ModelingDatasetDownload{
			Name: f.Name, Target: objectstore.DownloadTargetMesh(target),
		})
	}
	return connect.NewResponse(res), nil
}

// modelingDatasetsError passes a Connect error through, and hides anything
// else as Internal, logging it.
func (s *APIServer) modelingDatasetsError(rpc string, err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce
	}
	s.logger.Error(rpc+" failed", slog.Any("error", err))
	return connect.NewError(connect.CodeInternal, errors.New("internal error"))
}

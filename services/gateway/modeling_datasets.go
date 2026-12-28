package main

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/anypb"

	publicmodelingv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/modeling/v1"
	publicstoragev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/storage/v1"
	meshmodelingv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1"
	meshmodelingv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/modeling/v1/modelingv1connect"
	meshstoragev1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/storage/v1"
)

// ModelingDatasetServer serves ModelingDatasetsService: reads from the
// database reader, starting a dataset to job-runner
// (docs/archive/modeling-datasets/spec.md).
type ModelingDatasetServer struct {
	dbReaderClient  meshmodelingv1connect.ModelingDatasetsReadServiceClient
	jobRunnerClient meshmodelingv1connect.ModelingDatasetsJobServiceClient // nil when job-runner isn't configured
	operations      *OperationServer                                       // maps the operation returned
	logger          *slog.Logger
}

func (s *ModelingDatasetServer) CreateModelingDataset(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.CreateModelingDatasetRequest],
) (*connect.Response[publicmodelingv1.CreateModelingDatasetResponse], error) {
	s.logger.Debug("received CreateModelingDataset request")
	if s.jobRunnerClient == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("jobs are not enabled on this instance"))
	}
	m := req.Msg
	meshReq := connect.NewRequest(&meshmodelingv1.CreateModelingDatasetRequest{
		LegalAsOf:       m.LegalAsOf,
		SalesSince:      m.SalesSince,
		TransferCodeIds: m.TransferCodeIds,
		ValuationId:     m.ValuationId,
	})
	if traceparent := req.Header().Get("traceparent"); traceparent != "" {
		meshReq.Header().Set("traceparent", traceparent)
	}
	meshRes, err := s.jobRunnerClient.CreateModelingDataset(ctx, meshReq)
	if err != nil {
		s.logger.Warn("upstream CreateModelingDataset request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicmodelingv1.CreateModelingDatasetResponse{
		Operation: s.operations.mapOperation(meshRes.Msg.Operation),
	}), nil
}

func (s *ModelingDatasetServer) GetModelingDataset(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.GetModelingDatasetRequest],
) (*connect.Response[publicmodelingv1.GetModelingDatasetResponse], error) {
	s.logger.Debug("received GetModelingDataset request")
	meshRes, err := s.dbReaderClient.GetModelingDataset(ctx, connect.NewRequest(&meshmodelingv1.GetModelingDatasetRequest{
		Id: req.Msg.Id,
	}))
	if err != nil {
		s.logger.Error("upstream GetModelingDataset request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.GetModelingDatasetResponse{
		Dataset: mapModelingDataset(meshRes.Msg.Dataset),
	}), nil
}

func (s *ModelingDatasetServer) ListModelingDatasets(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.ListModelingDatasetsRequest],
) (*connect.Response[publicmodelingv1.ListModelingDatasetsResponse], error) {
	s.logger.Debug("received ListModelingDatasets request")
	meshRes, err := s.dbReaderClient.ListModelingDatasets(ctx, connect.NewRequest(&meshmodelingv1.ListModelingDatasetsRequest{
		First: pageSize(req.Msg.First), After: req.Msg.After,
	}))
	if err != nil {
		s.logger.Error("upstream ListModelingDatasets request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.ListModelingDatasetsResponse{
		Datasets: mapSlice(meshRes.Msg.Datasets, mapModelingDataset),
		PageInfo: mapPageInfo(meshRes.Msg.PageInfo),
	}), nil
}

func (s *ModelingDatasetServer) GetModelingDatasetDownloadUrls(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.GetModelingDatasetDownloadUrlsRequest],
) (*connect.Response[publicmodelingv1.GetModelingDatasetDownloadUrlsResponse], error) {
	s.logger.Debug("received GetModelingDatasetDownloadUrls request")
	meshReq := &meshmodelingv1.GetModelingDatasetDownloadUrlsRequest{Id: req.Msg.Id}
	for _, n := range req.Msg.Names {
		meshReq.Names = append(meshReq.Names, meshmodelingv1.ModelingDatasetFileName(n))
	}
	meshRes, err := s.dbReaderClient.GetModelingDatasetDownloadUrls(ctx, connect.NewRequest(meshReq))
	if err != nil {
		s.logger.Error("upstream GetModelingDatasetDownloadUrls request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.GetModelingDatasetDownloadUrlsResponse{
		Downloads: mapSlice(meshRes.Msg.Downloads, func(d *meshmodelingv1.ModelingDatasetDownload) *publicmodelingv1.ModelingDatasetDownload {
			return &publicmodelingv1.ModelingDatasetDownload{
				Name:   publicmodelingv1.ModelingDatasetFileName(d.GetName()),
				Target: mapDownloadTarget(d.Target),
			}
		}),
	}), nil
}

// mapModelingDatasetResponse maps a finished dataset operation's response.
func mapModelingDatasetResponse(a *anypb.Any) (*anypb.Any, error) {
	var m meshmodelingv1.ModelingDataset
	if err := a.UnmarshalTo(&m); err != nil {
		return nil, err
	}
	return anypb.New(mapModelingDataset(&m))
}

func mapModelingDataset(m *meshmodelingv1.ModelingDataset) *publicmodelingv1.ModelingDataset {
	if m == nil {
		return nil
	}
	return &publicmodelingv1.ModelingDataset{
		Id:              m.GetId(),
		LegalAsOf:       m.LegalAsOf,
		SalesSince:      m.SalesSince,
		TransferCodeIds: m.TransferCodeIds,
		ValuationId:     m.ValuationId,
		ReadAt:          m.ReadAt,
		SchemaVersion:   m.GetSchemaVersion(),
		CreateTime:      m.CreateTime,
		Files: mapSlice(m.Files, func(f *meshmodelingv1.ModelingDatasetFile) *publicmodelingv1.ModelingDatasetFile {
			return &publicmodelingv1.ModelingDatasetFile{
				Name:      publicmodelingv1.ModelingDatasetFileName(f.GetName()),
				RowCount:  f.RowCount,
				SizeBytes: f.GetSizeBytes(),
				Checksum:  mapChecksum(f.Checksum),
			}
		}),
	}
}

func mapDownloadTarget(m *meshstoragev1.DownloadTarget) *publicstoragev1.DownloadTarget {
	if m == nil {
		return nil
	}
	p := &publicstoragev1.DownloadTarget{ExpiresAt: m.ExpiresAt, Checksum: mapChecksum(m.Checksum)}
	if r := m.Request; r != nil {
		p.Request = &publicstoragev1.SignedRequest{Url: r.GetUrl(), Method: r.GetMethod(), RequiredHeaders: r.RequiredHeaders}
	}
	return p
}

func mapChecksum(m *meshstoragev1.Checksum) *publicstoragev1.Checksum {
	if m == nil {
		return nil
	}
	return &publicstoragev1.Checksum{Algorithm: publicstoragev1.ChecksumAlgorithm(m.GetAlgorithm()), Value: m.GetValue()}
}

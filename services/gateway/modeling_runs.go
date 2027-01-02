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

// ModelingRunServer serves ModelingRunsService: reads from the database
// reader, uploads and registering to job-runner (docs/archive/modeling-runs/spec.md).
type ModelingRunServer struct {
	dbReaderClient  meshmodelingv1connect.ModelingRunsReadServiceClient
	jobRunnerClient meshmodelingv1connect.ModelingRunsJobServiceClient // nil when job-runner isn't configured
	operations      *OperationServer                                   // maps the operation returned
	logger          *slog.Logger
}

func (s *ModelingRunServer) CreateModelingRunUploadUrls(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.CreateModelingRunUploadUrlsRequest],
) (*connect.Response[publicmodelingv1.CreateModelingRunUploadUrlsResponse], error) {
	s.logger.Debug("received CreateModelingRunUploadUrls request")
	if s.jobRunnerClient == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("jobs are not enabled on this instance"))
	}
	meshReq := connect.NewRequest(&meshmodelingv1.CreateModelingRunUploadUrlsRequest{
		Files: mapSlice(req.Msg.Files, func(f *publicmodelingv1.ModelingRunUploadFile) *meshmodelingv1.ModelingRunUploadFile {
			return &meshmodelingv1.ModelingRunUploadFile{
				Name: meshmodelingv1.ModelingRunFileName(f.GetName()),
				File: mapUploadRequestFields(f.File),
			}
		}),
	})
	if traceparent := req.Header().Get("traceparent"); traceparent != "" {
		meshReq.Header().Set("traceparent", traceparent)
	}
	meshRes, err := s.jobRunnerClient.CreateModelingRunUploadUrls(ctx, meshReq)
	if err != nil {
		s.logger.Warn("upstream CreateModelingRunUploadUrls request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.CreateModelingRunUploadUrlsResponse{
		Uploads: mapSlice(meshRes.Msg.Uploads, func(u *meshmodelingv1.ModelingRunUpload) *publicmodelingv1.ModelingRunUpload {
			return &publicmodelingv1.ModelingRunUpload{
				Name:   publicmodelingv1.ModelingRunFileName(u.GetName()),
				Target: mapUploadTarget(u.Target),
			}
		}),
	}), nil
}

func (s *ModelingRunServer) CreateModelingRun(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.CreateModelingRunRequest],
) (*connect.Response[publicmodelingv1.CreateModelingRunResponse], error) {
	s.logger.Debug("received CreateModelingRun request")
	if s.jobRunnerClient == nil {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("jobs are not enabled on this instance"))
	}
	meshReq := connect.NewRequest(&meshmodelingv1.CreateModelingRunRequest{UploadIds: req.Msg.UploadIds})
	if traceparent := req.Header().Get("traceparent"); traceparent != "" {
		meshReq.Header().Set("traceparent", traceparent)
	}
	meshRes, err := s.jobRunnerClient.CreateModelingRun(ctx, meshReq)
	if err != nil {
		s.logger.Warn("upstream CreateModelingRun request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.CreateModelingRunResponse{
		Operation: s.operations.mapOperation(meshRes.Msg.Operation),
	}), nil
}

func (s *ModelingRunServer) GetModelingRun(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.GetModelingRunRequest],
) (*connect.Response[publicmodelingv1.GetModelingRunResponse], error) {
	s.logger.Debug("received GetModelingRun request")
	meshRes, err := s.dbReaderClient.GetModelingRun(ctx, connect.NewRequest(&meshmodelingv1.GetModelingRunRequest{
		Id: req.Msg.Id,
	}))
	if err != nil {
		s.logger.Error("upstream GetModelingRun request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.GetModelingRunResponse{Run: mapModelingRun(meshRes.Msg.Run)}), nil
}

func (s *ModelingRunServer) ListModelingRuns(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.ListModelingRunsRequest],
) (*connect.Response[publicmodelingv1.ListModelingRunsResponse], error) {
	s.logger.Debug("received ListModelingRuns request")
	m := req.Msg
	meshReq := &meshmodelingv1.ListModelingRunsRequest{DatasetId: m.DatasetId, First: pageSize(m.First), After: m.After}
	if m.ValueKind != nil {
		meshReq.ValueKind = meshmodelingv1.ModelingRunValueKind(m.GetValueKind()).Enum()
	}
	meshRes, err := s.dbReaderClient.ListModelingRuns(ctx, connect.NewRequest(meshReq))
	if err != nil {
		s.logger.Error("upstream ListModelingRuns request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.ListModelingRunsResponse{
		Runs:     mapSlice(meshRes.Msg.Runs, mapModelingRun),
		PageInfo: mapPageInfo(meshRes.Msg.PageInfo),
	}), nil
}

func (s *ModelingRunServer) GetModelingRunDownloadUrls(
	ctx context.Context,
	req *connect.Request[publicmodelingv1.GetModelingRunDownloadUrlsRequest],
) (*connect.Response[publicmodelingv1.GetModelingRunDownloadUrlsResponse], error) {
	s.logger.Debug("received GetModelingRunDownloadUrls request")
	meshReq := &meshmodelingv1.GetModelingRunDownloadUrlsRequest{Id: req.Msg.Id}
	for _, n := range req.Msg.Names {
		meshReq.Names = append(meshReq.Names, meshmodelingv1.ModelingRunFileName(n))
	}
	meshRes, err := s.dbReaderClient.GetModelingRunDownloadUrls(ctx, connect.NewRequest(meshReq))
	if err != nil {
		s.logger.Error("upstream GetModelingRunDownloadUrls request failed", slog.Any("error", err))
		return nil, err
	}
	return connect.NewResponse(&publicmodelingv1.GetModelingRunDownloadUrlsResponse{
		Downloads: mapSlice(meshRes.Msg.Downloads, func(d *meshmodelingv1.ModelingRunDownload) *publicmodelingv1.ModelingRunDownload {
			return &publicmodelingv1.ModelingRunDownload{
				Name:   publicmodelingv1.ModelingRunFileName(d.GetName()),
				Target: mapDownloadTarget(d.Target),
			}
		}),
	}), nil
}

// mapModelingRunResponse maps a finished run operation's response.
func mapModelingRunResponse(a *anypb.Any) (*anypb.Any, error) {
	var m meshmodelingv1.ModelingRun
	if err := a.UnmarshalTo(&m); err != nil {
		return nil, err
	}
	return anypb.New(mapModelingRun(&m))
}

func mapModelingRun(m *meshmodelingv1.ModelingRun) *publicmodelingv1.ModelingRun {
	if m == nil {
		return nil
	}
	p := &publicmodelingv1.ModelingRun{
		Id:                    m.GetId(),
		DatasetId:             m.GetDatasetId(),
		RevisesId:             m.RevisesId,
		ValueKind:             publicmodelingv1.ModelingRunValueKind(m.GetValueKind()),
		PropertyRunId:         m.PropertyRunId,
		LandMethodDescription: m.LandMethodDescription,
		ValuationDate:         m.ValuationDate,
		FormatVersion:         m.GetFormatVersion(),
		Notes:                 m.Notes,
		ModelGroups:           mapSlice(m.ModelGroups, mapModelingRunModelGroup),
		Files: mapSlice(m.Files, func(f *meshmodelingv1.ModelingRunFile) *publicmodelingv1.ModelingRunFile {
			return &publicmodelingv1.ModelingRunFile{
				Name:      publicmodelingv1.ModelingRunFileName(f.GetName()),
				RowCount:  f.RowCount,
				SizeBytes: f.GetSizeBytes(),
				Checksum:  mapChecksum(f.Checksum),
			}
		}),
		CreateTime: m.CreateTime,
	}
	if m.LandMethod != nil {
		p.LandMethod = publicmodelingv1.ModelingLandMethod(m.GetLandMethod()).Enum()
	}
	if m.Tool != nil {
		p.Tool = &publicmodelingv1.ModelingTool{Name: m.Tool.GetName(), Version: m.Tool.GetVersion()}
	}
	return p
}

func mapModelingRunModelGroup(m *meshmodelingv1.ModelingRunModelGroup) *publicmodelingv1.ModelingRunModelGroup {
	p := &publicmodelingv1.ModelingRunModelGroup{
		Id:                    m.GetId(),
		Key:                   m.GetKey(),
		Name:                  m.GetName(),
		Models:                m.Models,
		EnsembleDescription:   m.EnsembleDescription,
		ParcelCount:           m.GetParcelCount(),
		NegativeValueCount:    m.GetNegativeValueCount(),
		SaleCount:             m.GetSaleCount(),
		ParcelLargestGapRatio: m.ParcelLargestGapRatio,
		ParcelRowsOffCount:    m.ParcelRowsOffCount,
		SaleLargestGapRatio:   m.SaleLargestGapRatio,
		SaleRowsOffCount:      m.SaleRowsOffCount,
	}
	if m.Ensemble != nil {
		p.Ensemble = publicmodelingv1.ModelingEnsemble(m.GetEnsemble()).Enum()
	}
	return p
}

func mapUploadRequestFields(p *publicstoragev1.UploadRequestFields) *meshstoragev1.UploadRequestFields {
	if p == nil {
		return nil
	}
	return &meshstoragev1.UploadRequestFields{
		SizeBytes:   p.GetSizeBytes(),
		ContentType: p.GetContentType(),
		Checksums: mapSlice(p.Checksums, func(c *publicstoragev1.Checksum) *meshstoragev1.Checksum {
			return &meshstoragev1.Checksum{Algorithm: meshstoragev1.ChecksumAlgorithm(c.GetAlgorithm()), Value: c.GetValue()}
		}),
	}
}

func mapUploadTarget(m *meshstoragev1.UploadTarget) *publicstoragev1.UploadTarget {
	if m == nil {
		return nil
	}
	p := &publicstoragev1.UploadTarget{UploadId: m.GetUploadId(), ExpiresAt: m.ExpiresAt}
	if r := m.GetSingle(); r != nil {
		p.Method = &publicstoragev1.UploadTarget_Single{Single: mapSignedRequest(r)}
	}
	return p
}

func mapSignedRequest(m *meshstoragev1.SignedRequest) *publicstoragev1.SignedRequest {
	if m == nil {
		return nil
	}
	return &publicstoragev1.SignedRequest{Url: m.GetUrl(), Method: m.GetMethod(), RequiredHeaders: m.RequiredHeaders}
}

package main

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"
	publiclandusesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/landuses/v1"
	meshlandusesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1"
	meshlandusesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1/landusesv1connect"
)

type LandUseServer struct {
	dbReaderClient meshlandusesv1connect.LandUsesReadServiceClient
	dbWriterClient meshlandusesv1connect.LandUsesWriteServiceClient // nil when writes are disabled
	logger         *slog.Logger
}

func (s *LandUseServer) GetLandUses(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.GetLandUsesRequest],
) (*connect.Response[publiclandusesv1.GetLandUsesResponse], error) {
	s.logger.Debug("received GetLandUses request")

	meshReq := connect.NewRequest(&meshlandusesv1.GetLandUsesRequest{})
	meshRes, err := s.dbReaderClient.GetLandUses(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetLandUses request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publiclandusesv1.GetLandUsesResponse{
		LandUses: mapLandUses(meshRes.Msg.LandUses),
	}

	return connect.NewResponse(publicRes), nil
}

func (s *LandUseServer) GetLandUseTypes(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.GetLandUseTypesRequest],
) (*connect.Response[publiclandusesv1.GetLandUseTypesResponse], error) {
	s.logger.Debug("received GetLandUseTypes request")

	meshReq := connect.NewRequest(&meshlandusesv1.GetLandUseTypesRequest{})
	meshRes, err := s.dbReaderClient.GetLandUseTypes(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetLandUseTypes request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicRes := &publiclandusesv1.GetLandUseTypesResponse{
		LandUseTypes: mapLandUseTypes(meshRes.Msg.LandUseTypes),
	}

	return connect.NewResponse(publicRes), nil
}

func mapLandUses(meshLandUses map[string]*meshlandusesv1.LandUse) map[string]*publiclandusesv1.LandUse {
	if meshLandUses == nil {
		return nil
	}
	publicLandUses := make(map[string]*publiclandusesv1.LandUse, len(meshLandUses))
	for k, v := range meshLandUses {
		if v == nil {
			continue
		}
		publicLandUses[k] = mapLandUse(v)
	}
	return publicLandUses
}

func mapLandUseTypes(meshTypes map[string]*meshlandusesv1.LandUseType) map[string]*publiclandusesv1.LandUseType {
	if meshTypes == nil {
		return nil
	}
	publicTypes := make(map[string]*publiclandusesv1.LandUseType, len(meshTypes))
	for k, v := range meshTypes {
		if v == nil {
			continue
		}
		publicTypes[k] = mapLandUseType(v)
	}
	return publicTypes
}

func mapLandUse(v *meshlandusesv1.LandUse) *publiclandusesv1.LandUse {
	if v == nil {
		return nil
	}
	return &publiclandusesv1.LandUse{
		Id:              v.Id,
		Name:            v.Name,
		Code:            v.Code,
		Description:     v.Description,
		LandUseTypeId:   v.LandUseTypeId,
		LandUseTypeName: v.LandUseTypeName,
		Etag:            v.Etag,
	}
}

func mapLandUseType(v *meshlandusesv1.LandUseType) *publiclandusesv1.LandUseType {
	if v == nil {
		return nil
	}
	return &publiclandusesv1.LandUseType{
		Id:          v.Id,
		Name:        v.Name,
		Code:        v.Code,
		Description: v.Description,
		Etag:        v.Etag,
	}
}

func mapLandUseFields(f *publiclandusesv1.LandUseFields) *meshlandusesv1.LandUseFields {
	if f == nil {
		return nil
	}
	return &meshlandusesv1.LandUseFields{
		Name:          f.Name,
		Code:          f.Code,
		Description:   f.Description,
		LandUseTypeId: f.LandUseTypeId,
	}
}

func mapLandUseTypeFields(f *publiclandusesv1.LandUseTypeFields) *meshlandusesv1.LandUseTypeFields {
	if f == nil {
		return nil
	}
	return &meshlandusesv1.LandUseTypeFields{
		Name:        f.Name,
		Code:        f.Code,
		Description: f.Description,
	}
}

// Land use writes (docs/archive/land-use-writes/spec.md) go to the database writer
// through forwardWrite: Unavailable without one, traceparent forwarded.

func (s *LandUseServer) CreateLandUse(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.CreateLandUseRequest],
) (*connect.Response[publiclandusesv1.CreateLandUseResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateLandUse", req, &meshlandusesv1.CreateLandUseRequest{
		Fields:   mapLandUseFields(req.Msg.Fields),
		LegacyId: req.Msg.LegacyId,
	}, func(ctx context.Context, r *connect.Request[meshlandusesv1.CreateLandUseRequest]) (*connect.Response[meshlandusesv1.CreateLandUseResponse], error) {
		return s.dbWriterClient.CreateLandUse(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publiclandusesv1.CreateLandUseResponse{LandUse: mapLandUse(res.GetLandUse())}), nil
}

func (s *LandUseServer) CorrectLandUse(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.CorrectLandUseRequest],
) (*connect.Response[publiclandusesv1.CorrectLandUseResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectLandUse", req, &meshlandusesv1.CorrectLandUseRequest{
		LandUseId:  req.Msg.LandUseId,
		Fields:     mapLandUseFields(req.Msg.Fields),
		UpdateMask: req.Msg.UpdateMask,
		Etag:       req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshlandusesv1.CorrectLandUseRequest]) (*connect.Response[meshlandusesv1.CorrectLandUseResponse], error) {
		return s.dbWriterClient.CorrectLandUse(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publiclandusesv1.CorrectLandUseResponse{LandUse: mapLandUse(res.GetLandUse())}), nil
}

func (s *LandUseServer) DeleteLandUse(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.DeleteLandUseRequest],
) (*connect.Response[publiclandusesv1.DeleteLandUseResponse], error) {
	_, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteLandUse", req, &meshlandusesv1.DeleteLandUseRequest{
		LandUseId: req.Msg.LandUseId,
		Etag:      req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshlandusesv1.DeleteLandUseRequest]) (*connect.Response[meshlandusesv1.DeleteLandUseResponse], error) {
		return s.dbWriterClient.DeleteLandUse(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publiclandusesv1.DeleteLandUseResponse{}), nil
}

func (s *LandUseServer) CreateLandUseType(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.CreateLandUseTypeRequest],
) (*connect.Response[publiclandusesv1.CreateLandUseTypeResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateLandUseType", req, &meshlandusesv1.CreateLandUseTypeRequest{
		Fields:   mapLandUseTypeFields(req.Msg.Fields),
		LegacyId: req.Msg.LegacyId,
	}, func(ctx context.Context, r *connect.Request[meshlandusesv1.CreateLandUseTypeRequest]) (*connect.Response[meshlandusesv1.CreateLandUseTypeResponse], error) {
		return s.dbWriterClient.CreateLandUseType(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publiclandusesv1.CreateLandUseTypeResponse{LandUseType: mapLandUseType(res.GetLandUseType())}), nil
}

func (s *LandUseServer) CorrectLandUseType(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.CorrectLandUseTypeRequest],
) (*connect.Response[publiclandusesv1.CorrectLandUseTypeResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectLandUseType", req, &meshlandusesv1.CorrectLandUseTypeRequest{
		LandUseTypeId: req.Msg.LandUseTypeId,
		Fields:        mapLandUseTypeFields(req.Msg.Fields),
		UpdateMask:    req.Msg.UpdateMask,
		Etag:          req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshlandusesv1.CorrectLandUseTypeRequest]) (*connect.Response[meshlandusesv1.CorrectLandUseTypeResponse], error) {
		return s.dbWriterClient.CorrectLandUseType(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publiclandusesv1.CorrectLandUseTypeResponse{LandUseType: mapLandUseType(res.GetLandUseType())}), nil
}

func (s *LandUseServer) DeleteLandUseType(
	ctx context.Context,
	req *connect.Request[publiclandusesv1.DeleteLandUseTypeRequest],
) (*connect.Response[publiclandusesv1.DeleteLandUseTypeResponse], error) {
	_, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteLandUseType", req, &meshlandusesv1.DeleteLandUseTypeRequest{
		LandUseTypeId: req.Msg.LandUseTypeId,
		Etag:          req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshlandusesv1.DeleteLandUseTypeRequest]) (*connect.Response[meshlandusesv1.DeleteLandUseTypeResponse], error) {
		return s.dbWriterClient.DeleteLandUseType(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publiclandusesv1.DeleteLandUseTypeResponse{}), nil
}

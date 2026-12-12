package main

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"
	publicaffordancesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/affordances/v1"
	meshaffordancesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1"
	meshaffordancesv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1/affordancesv1connect"
)

// AffordanceServer serves AffordancesService: affordance types
// (docs/archive/affordance-type-writes/spec.md).
type AffordanceServer struct {
	dbReaderClient meshaffordancesv1connect.AffordancesReadServiceClient
	dbWriterClient meshaffordancesv1connect.AffordancesWriteServiceClient // nil when writes are disabled
	logger         *slog.Logger
}

func (s *AffordanceServer) GetAffordanceTypes(
	ctx context.Context,
	req *connect.Request[publicaffordancesv1.GetAffordanceTypesRequest],
) (*connect.Response[publicaffordancesv1.GetAffordanceTypesResponse], error) {
	s.logger.Debug("received GetAffordanceTypes request")

	meshRes, err := s.dbReaderClient.GetAffordanceTypes(ctx, connect.NewRequest(&meshaffordancesv1.GetAffordanceTypesRequest{}))
	if err != nil {
		s.logger.Error("upstream GetAffordanceTypes request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	return connect.NewResponse(&publicaffordancesv1.GetAffordanceTypesResponse{
		AffordanceTypes: mapAffordanceTypes(meshRes.Msg.AffordanceTypes),
	}), nil
}

func mapAffordanceTypes(meshTypes map[string]*meshaffordancesv1.AffordanceType) map[string]*publicaffordancesv1.AffordanceType {
	if meshTypes == nil {
		return nil
	}
	publicTypes := make(map[string]*publicaffordancesv1.AffordanceType, len(meshTypes))
	for k, v := range meshTypes {
		if v == nil {
			continue
		}
		publicTypes[k] = mapAffordanceType(v)
	}
	return publicTypes
}

func mapAffordanceType(v *meshaffordancesv1.AffordanceType) *publicaffordancesv1.AffordanceType {
	if v == nil {
		return nil
	}
	return &publicaffordancesv1.AffordanceType{
		Id:             v.Id,
		Name:           v.Name,
		Code:           v.Code,
		Description:    v.Description,
		RequiresZoning: v.RequiresZoning,
		Etag:           v.Etag,
	}
}

func mapAffordanceTypeFields(f *publicaffordancesv1.AffordanceTypeFields) *meshaffordancesv1.AffordanceTypeFields {
	if f == nil {
		return nil
	}
	return &meshaffordancesv1.AffordanceTypeFields{
		Name:           f.Name,
		Code:           f.Code,
		Description:    f.Description,
		RequiresZoning: f.RequiresZoning,
	}
}

// Affordance type writes go to the database writer through forwardWrite:
// Unavailable without one, traceparent forwarded.

func (s *AffordanceServer) CreateAffordanceType(
	ctx context.Context,
	req *connect.Request[publicaffordancesv1.CreateAffordanceTypeRequest],
) (*connect.Response[publicaffordancesv1.CreateAffordanceTypeResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateAffordanceType", req, &meshaffordancesv1.CreateAffordanceTypeRequest{
		Fields:   mapAffordanceTypeFields(req.Msg.Fields),
		LegacyId: req.Msg.LegacyId,
	}, func(ctx context.Context, r *connect.Request[meshaffordancesv1.CreateAffordanceTypeRequest]) (*connect.Response[meshaffordancesv1.CreateAffordanceTypeResponse], error) {
		return s.dbWriterClient.CreateAffordanceType(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaffordancesv1.CreateAffordanceTypeResponse{AffordanceType: mapAffordanceType(res.GetAffordanceType())}), nil
}

func (s *AffordanceServer) CorrectAffordanceType(
	ctx context.Context,
	req *connect.Request[publicaffordancesv1.CorrectAffordanceTypeRequest],
) (*connect.Response[publicaffordancesv1.CorrectAffordanceTypeResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectAffordanceType", req, &meshaffordancesv1.CorrectAffordanceTypeRequest{
		AffordanceTypeId: req.Msg.AffordanceTypeId,
		Fields:           mapAffordanceTypeFields(req.Msg.Fields),
		UpdateMask:       req.Msg.UpdateMask,
		Etag:             req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaffordancesv1.CorrectAffordanceTypeRequest]) (*connect.Response[meshaffordancesv1.CorrectAffordanceTypeResponse], error) {
		return s.dbWriterClient.CorrectAffordanceType(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaffordancesv1.CorrectAffordanceTypeResponse{AffordanceType: mapAffordanceType(res.GetAffordanceType())}), nil
}

func (s *AffordanceServer) DeleteAffordanceType(
	ctx context.Context,
	req *connect.Request[publicaffordancesv1.DeleteAffordanceTypeRequest],
) (*connect.Response[publicaffordancesv1.DeleteAffordanceTypeResponse], error) {
	_, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteAffordanceType", req, &meshaffordancesv1.DeleteAffordanceTypeRequest{
		AffordanceTypeId: req.Msg.AffordanceTypeId,
		Etag:             req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshaffordancesv1.DeleteAffordanceTypeRequest]) (*connect.Response[meshaffordancesv1.DeleteAffordanceTypeResponse], error) {
		return s.dbWriterClient.DeleteAffordanceType(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicaffordancesv1.DeleteAffordanceTypeResponse{}), nil
}

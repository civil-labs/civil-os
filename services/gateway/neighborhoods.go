package main

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"
	publicneighborhoodsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1"
	meshneighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
	meshneighborhoodsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1/neighborhoodsv1connect"
)

// NeighborhoodServer serves NeighborhoodsService: neighborhood reads, and
// neighborhood and definition writes (docs/archive/neighborhood-writes/spec.md).
type NeighborhoodServer struct {
	dbReaderClient meshneighborhoodsv1connect.NeighborhoodsReadServiceClient
	dbWriterClient meshneighborhoodsv1connect.NeighborhoodsWriteServiceClient // nil when writes are disabled
	logger         *slog.Logger
}

func (s *NeighborhoodServer) GetNeighborhoodDefinitions(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.GetNeighborhoodDefinitionsRequest],
) (*connect.Response[publicneighborhoodsv1.GetNeighborhoodDefinitionsResponse], error) {
	s.logger.Debug("received GetNeighborhoodDefinitions request")

	meshReq := connect.NewRequest(&meshneighborhoodsv1.GetNeighborhoodDefinitionsRequest{})
	meshRes, err := s.dbReaderClient.GetNeighborhoodDefinitions(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetNeighborhoodDefinitions request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicDefinitions := make(map[string]*publicneighborhoodsv1.NeighborhoodDefinition, len(meshRes.Msg.NeighborhoodDefinitions))
	for k, v := range meshRes.Msg.NeighborhoodDefinitions {
		if v == nil {
			continue
		}
		publicDefinitions[k] = mapNeighborhoodDefinition(v)
	}

	return connect.NewResponse(&publicneighborhoodsv1.GetNeighborhoodDefinitionsResponse{
		NeighborhoodDefinitions: publicDefinitions,
	}), nil
}

func (s *NeighborhoodServer) GetNeighborhoods(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.GetNeighborhoodsRequest],
) (*connect.Response[publicneighborhoodsv1.GetNeighborhoodsResponse], error) {
	s.logger.Debug("received GetNeighborhoods request")

	meshReq := connect.NewRequest(&meshneighborhoodsv1.GetNeighborhoodsRequest{
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
	})
	meshRes, err := s.dbReaderClient.GetNeighborhoods(ctx, meshReq)
	if err != nil {
		s.logger.Error("upstream GetNeighborhoods request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}

	publicNeighborhoods := make(map[string]*publicneighborhoodsv1.Neighborhood, len(meshRes.Msg.Neighborhoods))
	for k, v := range meshRes.Msg.Neighborhoods {
		if v == nil {
			continue
		}
		publicNeighborhoods[k] = mapNeighborhood(v)
	}

	return connect.NewResponse(&publicneighborhoodsv1.GetNeighborhoodsResponse{
		Neighborhoods: publicNeighborhoods,
	}), nil
}

func (s *NeighborhoodServer) GetParcelNeighborhoodsByParcelId(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest],
) (*connect.Response[publicneighborhoodsv1.GetParcelNeighborhoodsByParcelIdResponse], error) {
	s.logger.Debug("received GetParcelNeighborhoodsByParcelId request", slog.Int("ids", len(req.Msg.ParcelIds)))

	meshRes, err := s.dbReaderClient.GetParcelNeighborhoodsByParcelId(ctx, connect.NewRequest(&meshneighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest{
		ParcelIds:                req.Msg.ParcelIds,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		LegalAsOf:                req.Msg.LegalAsOf,
	}))
	if err != nil {
		s.logger.Error("upstream GetParcelNeighborhoodsByParcelId request failed", slog.Any("error", err))
		return nil, err // keep the mesh status code
	}
	rows := make([]*publicneighborhoodsv1.ParcelNeighborhood, 0, len(meshRes.Msg.ParcelNeighborhoods))
	for _, pn := range meshRes.Msg.ParcelNeighborhoods {
		rows = append(rows, mapParcelNeighborhood(pn))
	}
	return connect.NewResponse(&publicneighborhoodsv1.GetParcelNeighborhoodsByParcelIdResponse{ParcelNeighborhoods: rows}), nil
}

func mapNeighborhoodDefinition(m *meshneighborhoodsv1.NeighborhoodDefinition) *publicneighborhoodsv1.NeighborhoodDefinition {
	if m == nil {
		return nil
	}
	return &publicneighborhoodsv1.NeighborhoodDefinition{
		Id:   m.GetId(),
		Name: m.GetName(),
		Etag: m.GetEtag(),
	}
}

func mapNeighborhood(m *meshneighborhoodsv1.Neighborhood) *publicneighborhoodsv1.Neighborhood {
	if m == nil {
		return nil
	}
	return &publicneighborhoodsv1.Neighborhood{
		Id:                       m.GetId(),
		Name:                     m.GetName(),
		NeighborhoodDefinitionId: m.GetNeighborhoodDefinitionId(),
		Etag:                     m.GetEtag(),
	}
}

func mapParcelNeighborhood(m *meshneighborhoodsv1.ParcelNeighborhood) *publicneighborhoodsv1.ParcelNeighborhood {
	return &publicneighborhoodsv1.ParcelNeighborhood{
		ParcelId:                 m.GetParcelId(),
		NeighborhoodDefinitionId: m.GetNeighborhoodDefinitionId(),
		NeighborhoodId:           m.GetNeighborhoodId(),
		Etag:                     m.GetEtag(),
		LegalValidFrom:           m.LegalValidFrom,
		LegalValidTo:             m.LegalValidTo,
	}
}

func mapNeighborhoodFields(f *publicneighborhoodsv1.NeighborhoodFields) *meshneighborhoodsv1.NeighborhoodFields {
	if f == nil {
		return nil
	}
	return &meshneighborhoodsv1.NeighborhoodFields{Name: f.Name}
}

func mapNeighborhoodDefinitionFields(f *publicneighborhoodsv1.NeighborhoodDefinitionFields) *meshneighborhoodsv1.NeighborhoodDefinitionFields {
	if f == nil {
		return nil
	}
	return &meshneighborhoodsv1.NeighborhoodDefinitionFields{Name: f.Name}
}

// Neighborhood and definition writes go to the database writer through
// forwardWrite: Unavailable without one, traceparent forwarded.

func (s *NeighborhoodServer) CreateNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.CreateNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.CreateNeighborhoodResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateNeighborhood", req, &meshneighborhoodsv1.CreateNeighborhoodRequest{
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		Fields:                   mapNeighborhoodFields(req.Msg.Fields),
		LegacyId:                 req.Msg.LegacyId,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.CreateNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.CreateNeighborhoodResponse], error) {
		return s.dbWriterClient.CreateNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.CreateNeighborhoodResponse{Neighborhood: mapNeighborhood(res.GetNeighborhood())}), nil
}

func (s *NeighborhoodServer) CorrectNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.CorrectNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.CorrectNeighborhoodResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectNeighborhood", req, &meshneighborhoodsv1.CorrectNeighborhoodRequest{
		NeighborhoodId: req.Msg.NeighborhoodId,
		Fields:         mapNeighborhoodFields(req.Msg.Fields),
		UpdateMask:     req.Msg.UpdateMask,
		Etag:           req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.CorrectNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.CorrectNeighborhoodResponse], error) {
		return s.dbWriterClient.CorrectNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.CorrectNeighborhoodResponse{Neighborhood: mapNeighborhood(res.GetNeighborhood())}), nil
}

func (s *NeighborhoodServer) DeleteNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.DeleteNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.DeleteNeighborhoodResponse], error) {
	_, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteNeighborhood", req, &meshneighborhoodsv1.DeleteNeighborhoodRequest{
		NeighborhoodId: req.Msg.NeighborhoodId,
		Etag:           req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.DeleteNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.DeleteNeighborhoodResponse], error) {
		return s.dbWriterClient.DeleteNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.DeleteNeighborhoodResponse{}), nil
}

func (s *NeighborhoodServer) CreateNeighborhoodDefinition(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.CreateNeighborhoodDefinitionRequest],
) (*connect.Response[publicneighborhoodsv1.CreateNeighborhoodDefinitionResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateNeighborhoodDefinition", req, &meshneighborhoodsv1.CreateNeighborhoodDefinitionRequest{
		Fields:   mapNeighborhoodDefinitionFields(req.Msg.Fields),
		LegacyId: req.Msg.LegacyId,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.CreateNeighborhoodDefinitionRequest]) (*connect.Response[meshneighborhoodsv1.CreateNeighborhoodDefinitionResponse], error) {
		return s.dbWriterClient.CreateNeighborhoodDefinition(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.CreateNeighborhoodDefinitionResponse{
		NeighborhoodDefinition: mapNeighborhoodDefinition(res.GetNeighborhoodDefinition()),
	}), nil
}

func (s *NeighborhoodServer) CorrectNeighborhoodDefinition(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.CorrectNeighborhoodDefinitionRequest],
) (*connect.Response[publicneighborhoodsv1.CorrectNeighborhoodDefinitionResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectNeighborhoodDefinition", req, &meshneighborhoodsv1.CorrectNeighborhoodDefinitionRequest{
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		Fields:                   mapNeighborhoodDefinitionFields(req.Msg.Fields),
		UpdateMask:               req.Msg.UpdateMask,
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.CorrectNeighborhoodDefinitionRequest]) (*connect.Response[meshneighborhoodsv1.CorrectNeighborhoodDefinitionResponse], error) {
		return s.dbWriterClient.CorrectNeighborhoodDefinition(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.CorrectNeighborhoodDefinitionResponse{
		NeighborhoodDefinition: mapNeighborhoodDefinition(res.GetNeighborhoodDefinition()),
	}), nil
}

func (s *NeighborhoodServer) DeleteNeighborhoodDefinition(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.DeleteNeighborhoodDefinitionRequest],
) (*connect.Response[publicneighborhoodsv1.DeleteNeighborhoodDefinitionResponse], error) {
	_, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteNeighborhoodDefinition", req, &meshneighborhoodsv1.DeleteNeighborhoodDefinitionRequest{
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.DeleteNeighborhoodDefinitionRequest]) (*connect.Response[meshneighborhoodsv1.DeleteNeighborhoodDefinitionResponse], error) {
		return s.dbWriterClient.DeleteNeighborhoodDefinition(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.DeleteNeighborhoodDefinitionResponse{}), nil
}

// Assignment writes go to the database writer through forwardWrite too.

func (s *NeighborhoodServer) CreateParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.CreateParcelNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.CreateParcelNeighborhoodResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CreateParcelNeighborhood", req, &meshneighborhoodsv1.CreateParcelNeighborhoodRequest{
		ParcelId:       req.Msg.ParcelId,
		NeighborhoodId: req.Msg.NeighborhoodId,
		EffectiveFrom:  req.Msg.EffectiveFrom,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.CreateParcelNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.CreateParcelNeighborhoodResponse], error) {
		return s.dbWriterClient.CreateParcelNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.CreateParcelNeighborhoodResponse{
		ParcelNeighborhood: mapWrittenParcelNeighborhood(res.GetParcelNeighborhood()),
	}), nil
}

func (s *NeighborhoodServer) CorrectParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.CorrectParcelNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.CorrectParcelNeighborhoodResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "CorrectParcelNeighborhood", req, &meshneighborhoodsv1.CorrectParcelNeighborhoodRequest{
		ParcelId:                 req.Msg.ParcelId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		NeighborhoodId:           req.Msg.NeighborhoodId,
		LegalAsOf:                req.Msg.LegalAsOf,
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.CorrectParcelNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.CorrectParcelNeighborhoodResponse], error) {
		return s.dbWriterClient.CorrectParcelNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.CorrectParcelNeighborhoodResponse{
		ParcelNeighborhood: mapWrittenParcelNeighborhood(res.GetParcelNeighborhood()),
	}), nil
}

func (s *NeighborhoodServer) ChangeParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.ChangeParcelNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.ChangeParcelNeighborhoodResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "ChangeParcelNeighborhood", req, &meshneighborhoodsv1.ChangeParcelNeighborhoodRequest{
		ParcelId:                 req.Msg.ParcelId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		NeighborhoodId:           req.Msg.NeighborhoodId,
		EffectiveFrom:            req.Msg.EffectiveFrom,
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.ChangeParcelNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.ChangeParcelNeighborhoodResponse], error) {
		return s.dbWriterClient.ChangeParcelNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.ChangeParcelNeighborhoodResponse{
		ParcelNeighborhood: mapWrittenParcelNeighborhood(res.GetParcelNeighborhood()),
	}), nil
}

func (s *NeighborhoodServer) DeleteParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.DeleteParcelNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.DeleteParcelNeighborhoodResponse], error) {
	_, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "DeleteParcelNeighborhood", req, &meshneighborhoodsv1.DeleteParcelNeighborhoodRequest{
		ParcelId:                 req.Msg.ParcelId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.DeleteParcelNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.DeleteParcelNeighborhoodResponse], error) {
		return s.dbWriterClient.DeleteParcelNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.DeleteParcelNeighborhoodResponse{}), nil
}

// mapWrittenParcelNeighborhood is mapParcelNeighborhood for a write's row,
// which may be missing from a malformed response.
func mapWrittenParcelNeighborhood(m *meshneighborhoodsv1.ParcelNeighborhood) *publicneighborhoodsv1.ParcelNeighborhood {
	if m == nil {
		return nil
	}
	return mapParcelNeighborhood(m)
}

func (s *NeighborhoodServer) RetireParcelNeighborhood(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.RetireParcelNeighborhoodRequest],
) (*connect.Response[publicneighborhoodsv1.RetireParcelNeighborhoodResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RetireParcelNeighborhood", req, &meshneighborhoodsv1.RetireParcelNeighborhoodRequest{
		ParcelId:                 req.Msg.ParcelId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		EffectiveTo:              req.Msg.EffectiveTo,
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.RetireParcelNeighborhoodRequest]) (*connect.Response[meshneighborhoodsv1.RetireParcelNeighborhoodResponse], error) {
		return s.dbWriterClient.RetireParcelNeighborhood(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.RetireParcelNeighborhoodResponse{
		ParcelNeighborhood: mapWrittenParcelNeighborhood(res.GetParcelNeighborhood()),
	}), nil
}

func (s *NeighborhoodServer) MoveParcelNeighborhoodBoundary(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.MoveParcelNeighborhoodBoundaryRequest],
) (*connect.Response[publicneighborhoodsv1.MoveParcelNeighborhoodBoundaryResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "MoveParcelNeighborhoodBoundary", req, &meshneighborhoodsv1.MoveParcelNeighborhoodBoundaryRequest{
		ParcelId:                 req.Msg.ParcelId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		Boundary:                 req.Msg.Boundary,
		MoveTo:                   req.Msg.MoveTo,
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.MoveParcelNeighborhoodBoundaryRequest]) (*connect.Response[meshneighborhoodsv1.MoveParcelNeighborhoodBoundaryResponse], error) {
		return s.dbWriterClient.MoveParcelNeighborhoodBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	out := make([]*publicneighborhoodsv1.ParcelNeighborhood, 0, len(res.GetParcelNeighborhoods()))
	for _, pn := range res.GetParcelNeighborhoods() {
		out = append(out, mapWrittenParcelNeighborhood(pn))
	}
	return connect.NewResponse(&publicneighborhoodsv1.MoveParcelNeighborhoodBoundaryResponse{ParcelNeighborhoods: out}), nil
}

func (s *NeighborhoodServer) RemoveParcelNeighborhoodBoundary(
	ctx context.Context,
	req *connect.Request[publicneighborhoodsv1.RemoveParcelNeighborhoodBoundaryRequest],
) (*connect.Response[publicneighborhoodsv1.RemoveParcelNeighborhoodBoundaryResponse], error) {
	res, err := forwardWrite(ctx, s.logger, s.dbWriterClient != nil, "RemoveParcelNeighborhoodBoundary", req, &meshneighborhoodsv1.RemoveParcelNeighborhoodBoundaryRequest{
		ParcelId:                 req.Msg.ParcelId,
		NeighborhoodDefinitionId: req.Msg.NeighborhoodDefinitionId,
		Boundary:                 req.Msg.Boundary,
		Keep:                     meshneighborhoodsv1.Keep(req.Msg.Keep), // the same values on both sides
		Etag:                     req.Msg.Etag,
	}, func(ctx context.Context, r *connect.Request[meshneighborhoodsv1.RemoveParcelNeighborhoodBoundaryRequest]) (*connect.Response[meshneighborhoodsv1.RemoveParcelNeighborhoodBoundaryResponse], error) {
		return s.dbWriterClient.RemoveParcelNeighborhoodBoundary(ctx, r)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&publicneighborhoodsv1.RemoveParcelNeighborhoodBoundaryResponse{
		ParcelNeighborhood: mapWrittenParcelNeighborhood(res.GetParcelNeighborhood()),
	}), nil
}

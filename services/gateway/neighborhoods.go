package main

import (
	"context"
	"log/slog"

	"connectrpc.com/connect"
	publicneighborhoodsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1"
	meshneighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
	meshneighborhoodsv1connect "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1/neighborhoodsv1connect"
)

type NeighborhoodServer struct {
	dbReaderClient meshneighborhoodsv1connect.NeighborhoodsReadServiceClient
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
		publicDefinitions[k] = &publicneighborhoodsv1.NeighborhoodDefinition{
			Id:   v.Id,
			Name: v.Name,
			Etag: v.Etag,
		}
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

func mapNeighborhood(m *meshneighborhoodsv1.Neighborhood) *publicneighborhoodsv1.Neighborhood {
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

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	meshneighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
)

func (s *APIServer) GetNeighborhoodDefinitions(
	ctx context.Context,
	req *connect.Request[meshneighborhoodsv1.GetNeighborhoodDefinitionsRequest],
) (*connect.Response[meshneighborhoodsv1.GetNeighborhoodDefinitionsResponse], error) {
	s.logger.Debug("received GetNeighborhoodDefinitions request")

	rows, err := s.db.Query(ctx, `
		SELECT
			public_id::text,
			name,
			system_updated_at
		FROM core.neighborhood_definitions
	`)
	if err != nil {
		s.logger.Error("failed to query neighborhood definitions", slog.Any("error", err))
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("database query error"))
	}
	defer rows.Close()

	defsMap := make(map[string]*meshneighborhoodsv1.NeighborhoodDefinition)
	for rows.Next() {
		var publicID, name string
		var version time.Time
		err := rows.Scan(
			&publicID,
			&name,
			&version,
		)
		if err != nil {
			s.logger.Error("failed to scan neighborhood definition row", slog.Any("error", err))
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("data scanning error"))
		}

		defsMap[publicID] = &meshneighborhoodsv1.NeighborhoodDefinition{
			Id:   publicID,
			Name: name,
			Etag: etag.EncodeVersion(etag.KindNeighborhoodDefinition, version),
		}
	}

	if err := rows.Err(); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("error reading database rows"))
	}

	return connect.NewResponse(&meshneighborhoodsv1.GetNeighborhoodDefinitionsResponse{
		NeighborhoodDefinitions: defsMap,
	}), nil
}

func (s *APIServer) GetNeighborhoods(
	ctx context.Context,
	req *connect.Request[meshneighborhoodsv1.GetNeighborhoodsRequest],
) (*connect.Response[meshneighborhoodsv1.GetNeighborhoodsResponse], error) {
	defID := req.Msg.NeighborhoodDefinitionId
	s.logger.Debug("received GetNeighborhoods request", slog.String("neighborhood_definition_id", req.Msg.GetNeighborhoodDefinitionId()))

	// The mesh has no validation, so check the ID before it reaches ::uuid.
	if defID != nil {
		if _, err := uuid.Parse(*defID); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("neighborhood_definition_id must be a UUID"))
		}
	}

	// Each neighborhood belongs to one definition. The filter returns the
	// definition's neighborhoods, used or not (docs/archive/neighborhood-writes/spec.md).
	rows, err := s.db.Query(ctx, `
		SELECT
			n.public_id::text,
			n.name,
			nd.public_id::text,
			n.system_updated_at
		FROM core.neighborhoods n
		JOIN core.neighborhood_definitions nd ON nd.neighborhood_definition_id = n.neighborhood_definition_id
		WHERE $1::uuid IS NULL OR nd.public_id = $1::uuid
	`, defID)
	if err != nil {
		s.logger.Error("failed to query neighborhoods", slog.Any("error", err))
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("database query error"))
	}
	defer rows.Close()

	neighborhoodsMap := make(map[string]*meshneighborhoodsv1.Neighborhood)
	for rows.Next() {
		var publicID, name, definitionID string
		var version time.Time
		err := rows.Scan(
			&publicID,
			&name,
			&definitionID,
			&version,
		)
		if err != nil {
			s.logger.Error("failed to scan neighborhood row", slog.Any("error", err))
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("data scanning error"))
		}

		neighborhoodsMap[publicID] = &meshneighborhoodsv1.Neighborhood{
			Id:                       publicID,
			Name:                     name,
			NeighborhoodDefinitionId: definitionID,
			Etag:                     etag.EncodeVersion(etag.KindNeighborhood, version),
		}
	}

	if err := rows.Err(); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("error reading database rows"))
	}

	return connect.NewResponse(&meshneighborhoodsv1.GetNeighborhoodsResponse{
		Neighborhoods: neighborhoodsMap,
	}), nil
}

// GetParcelNeighborhoodsByParcelId returns each requested parcel's assignment
// rows at legal_as_of, one per definition, or only under the one requested
// (docs/archive/neighborhood-writes/spec.md, Reads). Unknown and voided parcels are
// left out.
func (s *APIServer) GetParcelNeighborhoodsByParcelId(
	ctx context.Context,
	req *connect.Request[meshneighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest],
) (*connect.Response[meshneighborhoodsv1.GetParcelNeighborhoodsByParcelIdResponse], error) {
	s.logger.Debug("received GetParcelNeighborhoodsByParcelId request", slog.Int("ids", len(req.Msg.ParcelIds)))

	// The mesh has no validation, so check the IDs before they reach ::uuid.
	for _, id := range req.Msg.ParcelIds {
		if _, err := uuid.Parse(id); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("parcel_ids must be UUIDs"))
		}
	}
	defID := req.Msg.NeighborhoodDefinitionId
	if defID != nil {
		if _, err := uuid.Parse(*defID); err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("neighborhood_definition_id must be a UUID"))
		}
	}

	res := &meshneighborhoodsv1.GetParcelNeighborhoodsByParcelIdResponse{ParcelNeighborhoods: []*meshneighborhoodsv1.ParcelNeighborhood{}}
	if len(req.Msg.ParcelIds) == 0 {
		return connect.NewResponse(res), nil
	}
	rows, err := s.db.Query(ctx, `
		SELECT p.public_id::text, nd.public_id::text, n.public_id::text,
			lower(pn.legal_valid_range), upper(pn.legal_valid_range), pn.system_updated_at
		FROM core.parcel_neighborhoods pn
		JOIN core.parcels p ON p.parcel_id = pn.parcel_id AND NOT p.is_voided
		JOIN core.neighborhood_definitions nd ON nd.neighborhood_definition_id = pn.neighborhood_definition_id
		JOIN core.neighborhoods n ON n.neighborhood_id = pn.neighborhood_id
		WHERE pn.legal_valid_range @> $1::timestamptz
		  AND p.public_id = ANY($2::uuid[])
		  AND ($3::uuid IS NULL OR nd.public_id = $3::uuid)
		ORDER BY p.public_id, nd.public_id`,
		getTargetTime(req.Msg.LegalAsOf), req.Msg.ParcelIds, defID)
	if err != nil {
		return nil, s.dbError("parcel neighborhoods", err)
	}
	defer rows.Close()
	for rows.Next() {
		pn := &meshneighborhoodsv1.ParcelNeighborhood{}
		var legalFrom, legalTo *time.Time
		var version time.Time
		if err := rows.Scan(&pn.ParcelId, &pn.NeighborhoodDefinitionId, &pn.NeighborhoodId,
			&legalFrom, &legalTo, &version); err != nil {
			return nil, s.dbError("parcel neighborhoods", err)
		}
		if legalFrom != nil {
			pn.LegalValidFrom = timestamppb.New(*legalFrom)
		}
		if legalTo != nil {
			pn.LegalValidTo = timestamppb.New(*legalTo)
		}
		pn.Etag = etag.Encode(etag.KindParcelNeighborhood, legalFrom, version)
		res.ParcelNeighborhoods = append(res.ParcelNeighborhoods, pn)
	}
	if err := rows.Err(); err != nil {
		return nil, s.dbError("parcel neighborhoods", err)
	}
	return connect.NewResponse(res), nil
}

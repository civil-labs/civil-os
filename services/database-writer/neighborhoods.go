package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	neighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
)

// Neighborhood and definition writes (docs/neighborhood-writes/spec.md,
// Neighborhoods and definitions), through the shared reference table code
// in lookup_tables.go, as the land use writes are. A neighborhood's name is
// unique within its definition, so its table is scoped by it.

// NeighborhoodServer serves NeighborhoodsWriteService.
type NeighborhoodServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

// neighborhoodPaths are the paths a mask may name, on a neighborhood or a
// definition.
var neighborhoodPaths = []string{"name"}

var (
	neighborhoodDefinitions = lookupTable{
		noun:  "neighborhood definition",
		table: "core.neighborhood_definitions",
		idCol: "neighborhood_definition_id",
		kind:  etag.KindNeighborhoodDefinition,
		idKey: "neighborhood_definition_id",
		// Every assignment under a definition is to one of its
		// neighborhoods, so the neighborhoods are the only referrers to
		// check (spec, Delete).
		groups: []referrerGroup{
			{"neighborhood", `
				SELECT public_id::text FROM core.neighborhoods WHERE neighborhood_definition_id = $1 LIMIT $2`},
		},
	}
	neighborhoods = lookupTable{
		noun:  "neighborhood",
		table: "core.neighborhoods",
		idCol: "neighborhood_id",
		kind:  etag.KindNeighborhood,
		idKey: "neighborhood_id",
		scope: "neighborhood_definition_id",
		// Assignment rows, current or old, voided parcel or not (spec,
		// Delete). Both tables are indexed by neighborhood.
		groups: []referrerGroup{
			{"neighborhood assignment of parcel", `
				SELECT p.public_id::text FROM core.parcels p
				WHERE p.parcel_id IN (
					SELECT pn.parcel_id FROM core.parcel_neighborhoods pn WHERE pn.neighborhood_id = $1)
				LIMIT $2`},
			{"old version of neighborhood assignment of parcel", `
				SELECT p.public_id::text FROM core.parcels p
				WHERE p.parcel_id IN (
					SELECT h.parcel_id FROM core.parcel_neighborhoods_history h WHERE h.neighborhood_id = $1)
				LIMIT $2`},
		},
	}
)

// readNeighborhood returns a neighborhood as the reader builds it.
func readNeighborhood(ctx context.Context, tx pgx.Tx, id int64) (*neighborhoodsv1.Neighborhood, error) {
	n := &neighborhoodsv1.Neighborhood{}
	var version time.Time
	err := tx.QueryRow(ctx, `
		SELECT n.public_id::text, n.name, nd.public_id::text, n.system_updated_at
		FROM core.neighborhoods n
		JOIN core.neighborhood_definitions nd ON nd.neighborhood_definition_id = n.neighborhood_definition_id
		WHERE n.neighborhood_id = $1`, id).Scan(&n.Id, &n.Name, &n.NeighborhoodDefinitionId, &version)
	if err != nil {
		return nil, err
	}
	n.Etag = etag.EncodeVersion(etag.KindNeighborhood, version)
	return n, nil
}

// readNeighborhoodDefinition returns a definition as the reader builds it.
func readNeighborhoodDefinition(ctx context.Context, tx pgx.Tx, id int64) (*neighborhoodsv1.NeighborhoodDefinition, error) {
	d := &neighborhoodsv1.NeighborhoodDefinition{}
	var version time.Time
	err := tx.QueryRow(ctx, `
		SELECT public_id::text, name, system_updated_at
		FROM core.neighborhood_definitions WHERE neighborhood_definition_id = $1`, id).Scan(&d.Id, &d.Name, &version)
	if err != nil {
		return nil, err
	}
	d.Etag = etag.EncodeVersion(etag.KindNeighborhoodDefinition, version)
	return d, nil
}

// definitionID returns the internal ID of the definition with publicID. An
// unknown one is InvalidArgument: it's the caller's value (spec, Create).
func definitionID(ctx context.Context, tx pgx.Tx, publicID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		SELECT neighborhood_definition_id FROM core.neighborhood_definitions
		WHERE public_id = $1::uuid FOR KEY SHARE`, publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, invalid("neighborhood_definition_id %s names no neighborhood definition", publicID)
	}
	return id, err
}

// write runs fn in a transaction through inTx, mapping the tables'
// constraint violations (lookupConstraintError).
func (s *NeighborhoodServer) write(
	ctx context.Context,
	t lookupTable,
	rpc string,
	header interface{ Get(string) string },
	id string,
	fn func(tx pgx.Tx, traceID string) (any, error),
) (any, error) {
	return inTx(ctx, s.db, s.logger, t.noun, rpc, header, t.idKey, id, func(tx pgx.Tx, traceID string) (any, error) {
		out, err := fn(tx, traceID)
		if cErr := lookupConstraintError(err); cErr != nil {
			return nil, cErr
		}
		return out, err
	})
}

// checkCorrection checks a correction's ID, mask and fields, and returns the
// masked fields and the paths named.
func checkCorrection(idKey, id string, paths []string, name *string) (lookupFields, map[string]bool, error) {
	if err := checkUUID(idKey, id); err != nil {
		return lookupFields{}, nil, err
	}
	named, err := checkPaths(paths, neighborhoodPaths)
	if err != nil {
		return lookupFields{}, nil, err
	}
	f, err := masked(lookupFields{name: name}, named)
	if err != nil {
		return lookupFields{}, nil, err
	}
	return f, named, checkFields(f, false)
}

// CreateNeighborhood inserts a neighborhood in a definition (spec, Create).
func (s *NeighborhoodServer) CreateNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.CreateNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.CreateNeighborhoodResponse], error) {
	m := req.Msg
	if err := checkUUID("neighborhood_definition_id", m.GetNeighborhoodDefinitionId()); err != nil {
		return nil, err
	}
	f := lookupFields{name: m.GetFields().Name}
	if err := checkFields(f, true); err != nil {
		return nil, err
	}
	if err := checkLegacyID(m.LegacyId); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, neighborhoods, "CreateNeighborhood", req.Header(), "", func(tx pgx.Tx, traceID string) (any, error) {
		def, err := definitionID(ctx, tx, m.GetNeighborhoodDefinitionId())
		if err != nil {
			return nil, err
		}
		id, err := neighborhoods.create(ctx, tx, f, m.LegacyId, traceID, def)
		if err != nil {
			return nil, err
		}
		return readNeighborhood(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.CreateNeighborhoodResponse{Neighborhood: out.(*neighborhoodsv1.Neighborhood)}), nil
}

// CorrectNeighborhood overwrites the masked fields (spec, Correct).
func (s *NeighborhoodServer) CorrectNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.CorrectNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.CorrectNeighborhoodResponse], error) {
	m := req.Msg
	f, named, err := checkCorrection("neighborhood_id", m.GetNeighborhoodId(), m.GetUpdateMask().GetPaths(), m.GetFields().Name)
	if err != nil {
		return nil, err
	}
	out, err := s.write(ctx, neighborhoods, "CorrectNeighborhood", req.Header(), m.GetNeighborhoodId(), func(tx pgx.Tx, traceID string) (any, error) {
		id, err := neighborhoods.correct(ctx, tx, m.GetNeighborhoodId(), f, named, m.Etag, traceID)
		if err != nil {
			return nil, err
		}
		return readNeighborhood(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.CorrectNeighborhoodResponse{Neighborhood: out.(*neighborhoodsv1.Neighborhood)}), nil
}

// DeleteNeighborhood deletes a neighborhood no assignment refers to (spec,
// Delete).
func (s *NeighborhoodServer) DeleteNeighborhood(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.DeleteNeighborhoodRequest],
) (*connect.Response[neighborhoodsv1.DeleteNeighborhoodResponse], error) {
	m := req.Msg
	if err := checkUUID("neighborhood_id", m.GetNeighborhoodId()); err != nil {
		return nil, err
	}
	_, err := s.write(ctx, neighborhoods, "DeleteNeighborhood", req.Header(), m.GetNeighborhoodId(), func(tx pgx.Tx, _ string) (any, error) {
		return nil, neighborhoods.delete(ctx, tx, m.GetNeighborhoodId(), m.Etag)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.DeleteNeighborhoodResponse{}), nil
}

// CreateNeighborhoodDefinition inserts a definition (spec, Create).
func (s *NeighborhoodServer) CreateNeighborhoodDefinition(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.CreateNeighborhoodDefinitionRequest],
) (*connect.Response[neighborhoodsv1.CreateNeighborhoodDefinitionResponse], error) {
	m := req.Msg
	f := lookupFields{name: m.GetFields().Name}
	if err := checkFields(f, true); err != nil {
		return nil, err
	}
	if err := checkLegacyID(m.LegacyId); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, neighborhoodDefinitions, "CreateNeighborhoodDefinition", req.Header(), "", func(tx pgx.Tx, traceID string) (any, error) {
		id, err := neighborhoodDefinitions.create(ctx, tx, f, m.LegacyId, traceID, 0)
		if err != nil {
			return nil, err
		}
		return readNeighborhoodDefinition(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.CreateNeighborhoodDefinitionResponse{
		NeighborhoodDefinition: out.(*neighborhoodsv1.NeighborhoodDefinition),
	}), nil
}

// CorrectNeighborhoodDefinition overwrites the masked fields (spec, Correct).
func (s *NeighborhoodServer) CorrectNeighborhoodDefinition(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.CorrectNeighborhoodDefinitionRequest],
) (*connect.Response[neighborhoodsv1.CorrectNeighborhoodDefinitionResponse], error) {
	m := req.Msg
	f, named, err := checkCorrection("neighborhood_definition_id", m.GetNeighborhoodDefinitionId(), m.GetUpdateMask().GetPaths(), m.GetFields().Name)
	if err != nil {
		return nil, err
	}
	out, err := s.write(ctx, neighborhoodDefinitions, "CorrectNeighborhoodDefinition", req.Header(), m.GetNeighborhoodDefinitionId(), func(tx pgx.Tx, traceID string) (any, error) {
		id, err := neighborhoodDefinitions.correct(ctx, tx, m.GetNeighborhoodDefinitionId(), f, named, m.Etag, traceID)
		if err != nil {
			return nil, err
		}
		return readNeighborhoodDefinition(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.CorrectNeighborhoodDefinitionResponse{
		NeighborhoodDefinition: out.(*neighborhoodsv1.NeighborhoodDefinition),
	}), nil
}

// DeleteNeighborhoodDefinition deletes a definition with no neighborhoods
// (spec, Delete).
func (s *NeighborhoodServer) DeleteNeighborhoodDefinition(
	ctx context.Context,
	req *connect.Request[neighborhoodsv1.DeleteNeighborhoodDefinitionRequest],
) (*connect.Response[neighborhoodsv1.DeleteNeighborhoodDefinitionResponse], error) {
	m := req.Msg
	if err := checkUUID("neighborhood_definition_id", m.GetNeighborhoodDefinitionId()); err != nil {
		return nil, err
	}
	_, err := s.write(ctx, neighborhoodDefinitions, "DeleteNeighborhoodDefinition", req.Header(), m.GetNeighborhoodDefinitionId(), func(tx pgx.Tx, _ string) (any, error) {
		return nil, neighborhoodDefinitions.delete(ctx, tx, m.GetNeighborhoodDefinitionId(), m.Etag)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&neighborhoodsv1.DeleteNeighborhoodDefinitionResponse{}), nil
}

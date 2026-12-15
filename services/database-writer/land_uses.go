package main

import (
	"context"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	landusesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1"
)

// Land use and land use type writes (docs/archive/land-use-writes/spec.md). Neither
// table has legal time or history, so these are system-time writes, as the
// country writes are. Every correct and delete locks its row first, with or
// without an etag, so the name check and the write see the same row (plan,
// finding 10). The mesh has no protovalidate, so the writer checks the
// requests itself (finding 7).

// LandUseServer serves LandUsesWriteService.
type LandUseServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

var (
	landUses = lookupTable{
		noun:  "land use",
		table: "core.land_uses",
		idCol: "land_use_id",
		kind:  etag.KindLandUse,
		idKey: "land_use_id",
		// A land use is referred to by parcel attribute rows, current or
		// old, voided parcel or not (spec, DeleteLandUse). Current rows are
		// found through idx_parcel_attributes_land_use_id. History rows have
		// no foreign key and no index on land_use_id, so each parcel is
		// probed through idx_parcel_attributes_history_parcel_id, stopping
		// at the limit (plan, finding 11).
		groups: []referrerGroup{
			{"parcel", `
				SELECT p.public_id::text FROM core.parcels p
				WHERE p.parcel_id IN (
					SELECT DISTINCT pa.parcel_id FROM core.parcel_attributes pa
					WHERE pa.land_use_id = $1)
				LIMIT $2`},
			{"old version of parcel", `
				SELECT p.public_id::text FROM core.parcels p
				WHERE EXISTS (SELECT 1 FROM core.parcel_attributes_history h
				              WHERE h.parcel_id = p.parcel_id AND h.land_use_id = $1)
				LIMIT $2`},
		},
	}
	landUseTypes = lookupTable{
		noun:  "land use type",
		table: "core.land_use_types",
		idCol: "land_use_type_id",
		kind:  etag.KindLandUseType,
		idKey: "land_use_type_id",
		groups: []referrerGroup{
			{"land use", `
				SELECT public_id::text FROM core.land_uses WHERE land_use_type_id = $1 LIMIT $2`},
		},
	}
)

// The paths a mask may name.
var (
	landUsePaths     = []string{"name", "code", "description", "land_use_type_id"}
	landUseTypePaths = []string{"name", "code", "description"}
)

// readLandUse returns a land use as the reader builds it.
func readLandUse(ctx context.Context, tx pgx.Tx, id int64) (*landusesv1.LandUse, error) {
	lu := &landusesv1.LandUse{}
	var version time.Time
	err := tx.QueryRow(ctx, `
		SELECT lu.public_id::text, lu.name, COALESCE(lu.code, ''), COALESCE(lu.description, ''),
		       COALESCE(lut.public_id::text, ''), COALESCE(lut.name, ''), lu.system_updated_at
		FROM core.land_uses lu
		LEFT JOIN core.land_use_types lut ON lut.land_use_type_id = lu.land_use_type_id
		WHERE lu.land_use_id = $1`, id).Scan(
		&lu.Id, &lu.Name, &lu.Code, &lu.Description, &lu.LandUseTypeId, &lu.LandUseTypeName, &version)
	if err != nil {
		return nil, err
	}
	lu.Etag = etag.EncodeVersion(etag.KindLandUse, version)
	return lu, nil
}

// readLandUseType returns a land use type as the reader builds it.
func readLandUseType(ctx context.Context, tx pgx.Tx, id int64) (*landusesv1.LandUseType, error) {
	t := &landusesv1.LandUseType{}
	var version time.Time
	err := tx.QueryRow(ctx, `
		SELECT public_id::text, name, COALESCE(code, ''), COALESCE(description, ''), system_updated_at
		FROM core.land_use_types WHERE land_use_type_id = $1`, id).Scan(
		&t.Id, &t.Name, &t.Code, &t.Description, &version)
	if err != nil {
		return nil, err
	}
	t.Etag = etag.EncodeVersion(etag.KindLandUseType, version)
	return t, nil
}

func landUseFields(f *landusesv1.LandUseFields) lookupFields {
	return lookupFields{name: f.Name, code: f.Code, description: f.Description, typeID: f.LandUseTypeId}
}

func landUseTypeFields(f *landusesv1.LandUseTypeFields) lookupFields {
	return lookupFields{name: f.Name, code: f.Code, description: f.Description}
}

// write runs fn in a transaction through inTx, mapping the tables'
// constraint violations (lookupConstraintError).
func (s *LandUseServer) write(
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

// CreateLandUse inserts a land use (spec, CreateLandUse).
func (s *LandUseServer) CreateLandUse(
	ctx context.Context,
	req *connect.Request[landusesv1.CreateLandUseRequest],
) (*connect.Response[landusesv1.CreateLandUseResponse], error) {
	f := landUseFields(req.Msg.GetFields())
	if err := checkFields(f, true); err != nil {
		return nil, err
	}
	if err := checkLegacyID(req.Msg.LegacyId); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, landUses, "CreateLandUse", req.Header(), "", func(tx pgx.Tx, traceID string) (any, error) {
		id, err := landUses.create(ctx, tx, f, req.Msg.LegacyId, traceID, 0)
		if err != nil {
			return nil, err
		}
		return readLandUse(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&landusesv1.CreateLandUseResponse{LandUse: out.(*landusesv1.LandUse)}), nil
}

// CorrectLandUse overwrites the masked fields (spec, CorrectLandUse).
func (s *LandUseServer) CorrectLandUse(
	ctx context.Context,
	req *connect.Request[landusesv1.CorrectLandUseRequest],
) (*connect.Response[landusesv1.CorrectLandUseResponse], error) {
	m := req.Msg
	if err := checkUUID("land_use_id", m.GetLandUseId()); err != nil {
		return nil, err
	}
	named, err := checkPaths(m.GetUpdateMask().GetPaths(), landUsePaths)
	if err != nil {
		return nil, err
	}
	f, err := masked(landUseFields(m.GetFields()), named)
	if err != nil {
		return nil, err
	}
	if err := checkFields(f, false); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, landUses, "CorrectLandUse", req.Header(), m.GetLandUseId(), func(tx pgx.Tx, traceID string) (any, error) {
		id, err := landUses.correct(ctx, tx, m.GetLandUseId(), f, named, m.Etag, traceID)
		if err != nil {
			return nil, err
		}
		return readLandUse(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&landusesv1.CorrectLandUseResponse{LandUse: out.(*landusesv1.LandUse)}), nil
}

// DeleteLandUse deletes a land use no parcel has (spec, DeleteLandUse).
func (s *LandUseServer) DeleteLandUse(
	ctx context.Context,
	req *connect.Request[landusesv1.DeleteLandUseRequest],
) (*connect.Response[landusesv1.DeleteLandUseResponse], error) {
	m := req.Msg
	if err := checkUUID("land_use_id", m.GetLandUseId()); err != nil {
		return nil, err
	}
	_, err := s.write(ctx, landUses, "DeleteLandUse", req.Header(), m.GetLandUseId(), func(tx pgx.Tx, _ string) (any, error) {
		return nil, landUses.delete(ctx, tx, m.GetLandUseId(), m.Etag)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&landusesv1.DeleteLandUseResponse{}), nil
}

// CreateLandUseType inserts a land use type.
func (s *LandUseServer) CreateLandUseType(
	ctx context.Context,
	req *connect.Request[landusesv1.CreateLandUseTypeRequest],
) (*connect.Response[landusesv1.CreateLandUseTypeResponse], error) {
	f := landUseTypeFields(req.Msg.GetFields())
	if err := checkFields(f, true); err != nil {
		return nil, err
	}
	if err := checkLegacyID(req.Msg.LegacyId); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, landUseTypes, "CreateLandUseType", req.Header(), "", func(tx pgx.Tx, traceID string) (any, error) {
		id, err := landUseTypes.create(ctx, tx, f, req.Msg.LegacyId, traceID, 0)
		if err != nil {
			return nil, err
		}
		return readLandUseType(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&landusesv1.CreateLandUseTypeResponse{LandUseType: out.(*landusesv1.LandUseType)}), nil
}

// CorrectLandUseType overwrites the masked fields. Its land uses read the
// new name at once; their etags don't change.
func (s *LandUseServer) CorrectLandUseType(
	ctx context.Context,
	req *connect.Request[landusesv1.CorrectLandUseTypeRequest],
) (*connect.Response[landusesv1.CorrectLandUseTypeResponse], error) {
	m := req.Msg
	if err := checkUUID("land_use_type_id", m.GetLandUseTypeId()); err != nil {
		return nil, err
	}
	named, err := checkPaths(m.GetUpdateMask().GetPaths(), landUseTypePaths)
	if err != nil {
		return nil, err
	}
	f, err := masked(landUseTypeFields(m.GetFields()), named)
	if err != nil {
		return nil, err
	}
	if err := checkFields(f, false); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, landUseTypes, "CorrectLandUseType", req.Header(), m.GetLandUseTypeId(), func(tx pgx.Tx, traceID string) (any, error) {
		id, err := landUseTypes.correct(ctx, tx, m.GetLandUseTypeId(), f, named, m.Etag, traceID)
		if err != nil {
			return nil, err
		}
		return readLandUseType(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&landusesv1.CorrectLandUseTypeResponse{LandUseType: out.(*landusesv1.LandUseType)}), nil
}

// DeleteLandUseType deletes a type no land use has.
func (s *LandUseServer) DeleteLandUseType(
	ctx context.Context,
	req *connect.Request[landusesv1.DeleteLandUseTypeRequest],
) (*connect.Response[landusesv1.DeleteLandUseTypeResponse], error) {
	m := req.Msg
	if err := checkUUID("land_use_type_id", m.GetLandUseTypeId()); err != nil {
		return nil, err
	}
	_, err := s.write(ctx, landUseTypes, "DeleteLandUseType", req.Header(), m.GetLandUseTypeId(), func(tx pgx.Tx, _ string) (any, error) {
		return nil, landUseTypes.delete(ctx, tx, m.GetLandUseTypeId(), m.Etag)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&landusesv1.DeleteLandUseTypeResponse{}), nil
}

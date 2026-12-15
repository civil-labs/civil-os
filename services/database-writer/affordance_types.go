package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	affordancesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1"
)

// Affordance type writes (docs/archive/affordance-type-writes/spec.md), through the
// shared reference table code in lookup_tables.go, as the land use and
// improvement type writes are.

// AffordanceServer serves AffordancesWriteService. Parcel affordance writes
// can extend it later.
type AffordanceServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

// affordanceTypePaths are the paths a mask may name.
var affordanceTypePaths = []string{"name", "code", "description", "requires_zoning"}

// affordanceLockClass is the advisory lock class that orders marking a type
// as requiring a zoning against writes of zoning-less affordances of it. The
// trigger functions core.check_affordance_requires_zoning and
// core.check_affordance_type_requires_zoning in database/schema/schema.pg.hcl
// take the same class (plan, finding 9).
const affordanceLockClass = 41

var affordanceTypes = lookupTable{
	noun:  "affordance type",
	table: "core.affordance_types",
	idCol: "affordance_type_id",
	kind:  etag.KindAffordanceType,
	idKey: "affordance_type_id",
	// An affordance type is referred to by parcel affordance rows, current
	// or old, voided parcel or not (spec, DeleteAffordanceType). Neither
	// table is indexed by type: current rows are scanned, and each parcel's
	// history is probed through idx_parcel_affordances_history_parcel_id,
	// stopping at the limit (plan, finding 10).
	groups: []referrerGroup{
		{"parcel affordance on parcel", `
			SELECT p.public_id::text FROM core.parcels p
			WHERE p.parcel_id IN (
				SELECT DISTINCT pa.parcel_id FROM core.parcel_affordances pa
				WHERE pa.affordance_type_id = $1)
			LIMIT $2`},
		{"old version of parcel affordance on parcel", `
			SELECT p.public_id::text FROM core.parcels p
			WHERE EXISTS (SELECT 1 FROM core.parcel_affordances_history h
			              WHERE h.parcel_id = p.parcel_id AND h.affordance_type_id = $1)
			LIMIT $2`},
	},
	beforeCorrect: checkRequiresZoning,
}

// zoninglessAffordances lists parcels with a current affordance of a type and
// no zoning.
var zoninglessAffordances = []referrerGroup{
	{"parcel affordance without a zoning on parcel", `
		SELECT p.public_id::text FROM core.parcels p
		WHERE p.parcel_id IN (
			SELECT DISTINCT pa.parcel_id FROM core.parcel_affordances pa
			WHERE pa.affordance_type_id = $1 AND pa.zoning_id IS NULL)
		LIMIT $2`},
}

// checkRequiresZoning refuses to mark a type as requiring a zoning while an
// affordance of it has none, naming their parcels (spec,
// CorrectAffordanceType). It takes the exclusive advisory lock first, as the
// trigger core.check_affordance_type_requires_zoning does, so no zoning-less
// affordance of the type can commit between the check and the update. The
// trigger is the backstop.
func checkRequiresZoning(ctx context.Context, tx pgx.Tx, id int64, cols map[string]any) error {
	if on, _ := cols["requires_zoning"].(bool); !on {
		return nil
	}
	var name string
	var already bool
	if err := tx.QueryRow(ctx,
		`SELECT name, requires_zoning FROM core.affordance_types WHERE affordance_type_id = $1`, id).Scan(&name, &already); err != nil {
		return err
	}
	if already {
		return nil
	}
	if _, err := tx.Exec(ctx, `SELECT pg_catalog.pg_advisory_xact_lock($1, $2::int)`, affordanceLockClass, id); err != nil {
		return err
	}
	return rowReferrers(ctx, tx, fmt.Sprintf("require a zoning for affordance type %q", name), zoninglessAffordances, id)
}

func affordanceTypeFields(f *affordancesv1.AffordanceTypeFields) lookupFields {
	return lookupFields{name: f.Name, code: f.Code, description: f.Description, requiresZoning: f.RequiresZoning}
}

// readAffordanceType returns an affordance type as the reader builds it.
func readAffordanceType(ctx context.Context, tx pgx.Tx, id int64) (*affordancesv1.AffordanceType, error) {
	t := &affordancesv1.AffordanceType{}
	var version time.Time
	err := tx.QueryRow(ctx, `
		SELECT public_id::text, name, COALESCE(code, ''), COALESCE(description, ''), requires_zoning, system_updated_at
		FROM core.affordance_types WHERE affordance_type_id = $1`, id).Scan(
		&t.Id, &t.Name, &t.Code, &t.Description, &t.RequiresZoning, &version)
	if err != nil {
		return nil, err
	}
	t.Etag = etag.EncodeVersion(etag.KindAffordanceType, version)
	return t, nil
}

// write runs fn in a transaction through inTx, mapping the table's
// constraint violations (lookupConstraintError).
func (s *AffordanceServer) write(
	ctx context.Context,
	rpc string,
	header interface{ Get(string) string },
	id string,
	fn func(tx pgx.Tx, traceID string) (*affordancesv1.AffordanceType, error),
) (*affordancesv1.AffordanceType, error) {
	t := affordanceTypes
	return inTx(ctx, s.db, s.logger, t.noun, rpc, header, t.idKey, id, func(tx pgx.Tx, traceID string) (*affordancesv1.AffordanceType, error) {
		out, err := fn(tx, traceID)
		if cErr := lookupConstraintError(err); cErr != nil {
			return nil, cErr
		}
		return out, err
	})
}

// CreateAffordanceType inserts an affordance type (spec,
// CreateAffordanceType).
func (s *AffordanceServer) CreateAffordanceType(
	ctx context.Context,
	req *connect.Request[affordancesv1.CreateAffordanceTypeRequest],
) (*connect.Response[affordancesv1.CreateAffordanceTypeResponse], error) {
	f := affordanceTypeFields(req.Msg.GetFields())
	if err := checkFields(f, true); err != nil {
		return nil, err
	}
	if err := checkLegacyID(req.Msg.LegacyId); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, "CreateAffordanceType", req.Header(), "", func(tx pgx.Tx, traceID string) (*affordancesv1.AffordanceType, error) {
		id, err := affordanceTypes.create(ctx, tx, f, req.Msg.LegacyId, traceID, 0)
		if err != nil {
			return nil, err
		}
		return readAffordanceType(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&affordancesv1.CreateAffordanceTypeResponse{AffordanceType: out}), nil
}

// CorrectAffordanceType overwrites the masked fields (spec,
// CorrectAffordanceType).
func (s *AffordanceServer) CorrectAffordanceType(
	ctx context.Context,
	req *connect.Request[affordancesv1.CorrectAffordanceTypeRequest],
) (*connect.Response[affordancesv1.CorrectAffordanceTypeResponse], error) {
	m := req.Msg
	if err := checkUUID("affordance_type_id", m.GetAffordanceTypeId()); err != nil {
		return nil, err
	}
	named, err := checkPaths(m.GetUpdateMask().GetPaths(), affordanceTypePaths)
	if err != nil {
		return nil, err
	}
	f, err := masked(affordanceTypeFields(m.GetFields()), named)
	if err != nil {
		return nil, err
	}
	if err := checkFields(f, false); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, "CorrectAffordanceType", req.Header(), m.GetAffordanceTypeId(), func(tx pgx.Tx, traceID string) (*affordancesv1.AffordanceType, error) {
		id, err := affordanceTypes.correct(ctx, tx, m.GetAffordanceTypeId(), f, named, m.Etag, traceID)
		if err != nil {
			return nil, err
		}
		return readAffordanceType(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&affordancesv1.CorrectAffordanceTypeResponse{AffordanceType: out}), nil
}

// DeleteAffordanceType deletes a type no parcel affordance has (spec,
// DeleteAffordanceType).
func (s *AffordanceServer) DeleteAffordanceType(
	ctx context.Context,
	req *connect.Request[affordancesv1.DeleteAffordanceTypeRequest],
) (*connect.Response[affordancesv1.DeleteAffordanceTypeResponse], error) {
	m := req.Msg
	if err := checkUUID("affordance_type_id", m.GetAffordanceTypeId()); err != nil {
		return nil, err
	}
	_, err := s.write(ctx, "DeleteAffordanceType", req.Header(), m.GetAffordanceTypeId(), func(tx pgx.Tx, _ string) (*affordancesv1.AffordanceType, error) {
		return nil, affordanceTypes.delete(ctx, tx, m.GetAffordanceTypeId(), m.Etag)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&affordancesv1.DeleteAffordanceTypeResponse{}), nil
}

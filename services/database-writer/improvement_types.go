package main

import (
	"context"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/civil-labs/civil-os/internal/etag"
	improvementsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/improvements/v1"
)

// Improvement type writes (docs/archive/improvement-type-writes/spec.md), through the
// shared reference table code in lookup_tables.go, as the land use writes
// are.

// ImprovementServer serves ImprovementsWriteService. Improvement writes
// extend it later.
type ImprovementServer struct {
	db     *pgxpool.Pool
	logger *slog.Logger
}

// improvementTypePaths are the paths a mask may name.
var improvementTypePaths = []string{"name", "code", "description"}

var improvementTypes = lookupTable{
	noun:  "improvement type",
	table: "core.improvement_types",
	idCol: "improvement_type_id",
	kind:  etag.KindImprovementType,
	idKey: "improvement_type_id",
	// An improvement type is referred to by improvement attribute rows,
	// current or old, voided improvement or not (spec, DeleteImprovementType).
	// Current rows are found through
	// idx_improvement_attributes_improvement_type_id. History rows have no
	// foreign key and no index on the type, so each improvement is probed
	// through idx_improvement_attributes_history_improvement_id, stopping at
	// the limit (plan, finding 8).
	groups: []referrerGroup{
		{"improvement", `
			SELECT i.public_id::text FROM core.improvements i
			WHERE i.improvement_id IN (
				SELECT DISTINCT ia.improvement_id FROM core.improvement_attributes ia
				WHERE ia.improvement_type_id = $1)
			LIMIT $2`},
		{"old version of improvement", `
			SELECT i.public_id::text FROM core.improvements i
			WHERE EXISTS (SELECT 1 FROM core.improvement_attributes_history h
			              WHERE h.improvement_id = i.improvement_id AND h.improvement_type_id = $1)
			LIMIT $2`},
	},
}

func improvementTypeFields(f *improvementsv1.ImprovementTypeFields) lookupFields {
	return lookupFields{name: f.Name, code: f.Code, description: f.Description}
}

// readImprovementType returns an improvement type as the reader builds it.
func readImprovementType(ctx context.Context, tx pgx.Tx, id int64) (*improvementsv1.ImprovementType, error) {
	t := &improvementsv1.ImprovementType{}
	var version time.Time
	err := tx.QueryRow(ctx, `
		SELECT public_id::text, name, COALESCE(code, ''), COALESCE(description, ''), system_updated_at
		FROM core.improvement_types WHERE improvement_type_id = $1`, id).Scan(
		&t.Id, &t.Name, &t.Code, &t.Description, &version)
	if err != nil {
		return nil, err
	}
	t.Etag = etag.EncodeVersion(etag.KindImprovementType, version)
	return t, nil
}

// write runs fn in a transaction through inTx, mapping the table's
// constraint violations (lookupConstraintError).
func (s *ImprovementServer) write(
	ctx context.Context,
	rpc string,
	header interface{ Get(string) string },
	id string,
	fn func(tx pgx.Tx, traceID string) (*improvementsv1.ImprovementType, error),
) (*improvementsv1.ImprovementType, error) {
	t := improvementTypes
	return inTx(ctx, s.db, s.logger, t.noun, rpc, header, t.idKey, id, func(tx pgx.Tx, traceID string) (*improvementsv1.ImprovementType, error) {
		out, err := fn(tx, traceID)
		if cErr := lookupConstraintError(err); cErr != nil {
			return nil, cErr
		}
		return out, err
	})
}

// CreateImprovementType inserts an improvement type (spec,
// CreateImprovementType).
func (s *ImprovementServer) CreateImprovementType(
	ctx context.Context,
	req *connect.Request[improvementsv1.CreateImprovementTypeRequest],
) (*connect.Response[improvementsv1.CreateImprovementTypeResponse], error) {
	f := improvementTypeFields(req.Msg.GetFields())
	if err := checkFields(f, true); err != nil {
		return nil, err
	}
	if err := checkLegacyID(req.Msg.LegacyId); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, "CreateImprovementType", req.Header(), "", func(tx pgx.Tx, traceID string) (*improvementsv1.ImprovementType, error) {
		id, err := improvementTypes.create(ctx, tx, f, req.Msg.LegacyId, traceID, 0)
		if err != nil {
			return nil, err
		}
		return readImprovementType(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&improvementsv1.CreateImprovementTypeResponse{ImprovementType: out}), nil
}

// CorrectImprovementType overwrites the masked fields (spec,
// CorrectImprovementType).
func (s *ImprovementServer) CorrectImprovementType(
	ctx context.Context,
	req *connect.Request[improvementsv1.CorrectImprovementTypeRequest],
) (*connect.Response[improvementsv1.CorrectImprovementTypeResponse], error) {
	m := req.Msg
	if err := checkUUID("improvement_type_id", m.GetImprovementTypeId()); err != nil {
		return nil, err
	}
	named, err := checkPaths(m.GetUpdateMask().GetPaths(), improvementTypePaths)
	if err != nil {
		return nil, err
	}
	f, err := masked(improvementTypeFields(m.GetFields()), named)
	if err != nil {
		return nil, err
	}
	if err := checkFields(f, false); err != nil {
		return nil, err
	}
	out, err := s.write(ctx, "CorrectImprovementType", req.Header(), m.GetImprovementTypeId(), func(tx pgx.Tx, traceID string) (*improvementsv1.ImprovementType, error) {
		id, err := improvementTypes.correct(ctx, tx, m.GetImprovementTypeId(), f, named, m.Etag, traceID)
		if err != nil {
			return nil, err
		}
		return readImprovementType(ctx, tx, id)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&improvementsv1.CorrectImprovementTypeResponse{ImprovementType: out}), nil
}

// DeleteImprovementType deletes a type no improvement has (spec,
// DeleteImprovementType).
func (s *ImprovementServer) DeleteImprovementType(
	ctx context.Context,
	req *connect.Request[improvementsv1.DeleteImprovementTypeRequest],
) (*connect.Response[improvementsv1.DeleteImprovementTypeResponse], error) {
	m := req.Msg
	if err := checkUUID("improvement_type_id", m.GetImprovementTypeId()); err != nil {
		return nil, err
	}
	_, err := s.write(ctx, "DeleteImprovementType", req.Header(), m.GetImprovementTypeId(), func(tx pgx.Tx, _ string) (*improvementsv1.ImprovementType, error) {
		return nil, improvementTypes.delete(ctx, tx, m.GetImprovementTypeId(), m.Etag)
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&improvementsv1.DeleteImprovementTypeResponse{}), nil
}

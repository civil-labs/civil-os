package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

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

// Limits from the spec, in characters. A name's limit counts it trimmed.
const (
	maxLandUseNameLen        = 200
	maxLandUseCodeLen        = 50
	maxLandUseDescriptionLen = 2000
	maxLegacyIDLen           = 1000
)

// lookupTable is one of the two tables, with what its writes need to know.
type lookupTable struct {
	noun   string // in messages: "land use"
	table  string
	idCol  string
	kind   etag.Kind
	idKey  string // the request's ID field, for logs
	groups []referrerGroup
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

// lookupFields are the writable columns both tables share, and, for a land
// use, its type.
type lookupFields struct {
	name, code, description *string
	typeID                  *string // land uses only
}

// The paths a mask may name.
var (
	landUsePaths     = []string{"name", "code", "description", "land_use_type_id"}
	landUseTypePaths = []string{"name", "code", "description"}
)

// checkPaths returns the set of paths the mask names. It must name at least
// one, each once, and only paths in allowed.
func checkPaths(paths []string, allowed []string) (map[string]bool, error) {
	if len(paths) == 0 {
		return nil, invalid("update_mask is required and must name at least one of %s", strings.Join(allowed, ", "))
	}
	named := map[string]bool{}
	for _, p := range paths {
		ok := false
		for _, a := range allowed {
			ok = ok || p == a
		}
		if !ok {
			return nil, invalid("update_mask path %q is not a writable field: use %s", p, strings.Join(allowed, ", "))
		}
		if named[p] {
			return nil, invalid("update_mask names %q more than once", p)
		}
		named[p] = true
	}
	return named, nil
}

// checkFields checks every set field, and that name is set when nameRequired.
// It checks a name's length as sent only for the upper bound; the writer
// checks the trimmed name again in the transaction.
func checkFields(f lookupFields, nameRequired bool) error {
	if f.name == nil && nameRequired {
		return invalid("name is required")
	}
	if f.name != nil {
		if err := checkLen("name", *f.name, maxLandUseNameLen); err != nil {
			return err
		}
	}
	if f.code != nil {
		if err := checkLen("code", *f.code, maxLandUseCodeLen); err != nil {
			return err
		}
	}
	if f.description != nil {
		if err := checkLen("description", *f.description, maxLandUseDescriptionLen); err != nil {
			return err
		}
	}
	if f.typeID != nil {
		if err := checkUUID("land_use_type_id", *f.typeID); err != nil {
			return err
		}
	}
	return nil
}

// checkLen requires 1 to max characters. A field that is set must not be
// empty: to clear one, mask it and leave it unset.
func checkLen(field, value string, max int) error {
	if n := utf8.RuneCountInString(value); n < 1 || n > max {
		return invalid("%s must be 1 to %d characters, not %d", field, max, n)
	}
	return nil
}

// masked keeps only the fields the mask names, so a field set but not
// masked is ignored, unchecked. A masked name must be set (spec, Validation).
func masked(f lookupFields, named map[string]bool) (lookupFields, error) {
	if named["name"] && f.name == nil {
		return f, invalid("name is in update_mask but unset: a name can't be cleared")
	}
	var out lookupFields
	if named["name"] {
		out.name = f.name
	}
	if named["code"] {
		out.code = f.code
	}
	if named["description"] {
		out.description = f.description
	}
	if named["land_use_type_id"] {
		out.typeID = f.typeID
	}
	return out, nil
}

// trimName trims a name with core.trim_space, the trim core.normalize_name
// uses, and checks the result (plan, finding 8).
func trimName(ctx context.Context, tx pgx.Tx, name string) (string, error) {
	var trimmed string
	if err := tx.QueryRow(ctx, `SELECT core.trim_space($1)`, name).Scan(&trimmed); err != nil {
		return "", err
	}
	if trimmed == "" {
		return "", invalid("name is only whitespace")
	}
	return trimmed, checkLen("name", trimmed, maxLandUseNameLen)
}

// checkNameFree fails with AlreadyExists, naming the holder, when another row
// of t has a name that normalizes like name. except is the row being
// corrected, or 0. The unique index is the backstop for a concurrent write
// (plan, finding 9).
func (t lookupTable) checkNameFree(ctx context.Context, tx pgx.Tx, name string, except int64) error {
	var holderID, holderName string
	err := tx.QueryRow(ctx, `
		SELECT public_id::text, name FROM `+t.table+`
		WHERE core.normalize_name(name) = core.normalize_name($1) AND `+t.idCol+` <> $2`,
		name, except).Scan(&holderID, &holderName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf(
		"the name %q is already used by %s %s (%q)", name, t.noun, holderID, holderName))
}

// lock locks a row and returns its internal ID, name and version. An
// unknown row is NotFound.
func (t lookupTable) lock(ctx context.Context, tx pgx.Tx, publicID string) (id int64, name string, version time.Time, err error) {
	err = tx.QueryRow(ctx, `
		SELECT `+t.idCol+`, name, system_updated_at FROM `+t.table+`
		WHERE public_id = $1::uuid FOR UPDATE`, publicID).Scan(&id, &name, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		err = connect.NewError(connect.CodeNotFound, fmt.Errorf("%s %s not found", t.noun, publicID))
	}
	return id, name, version, err
}

// checkEtag compares a sent etag with the locked row's version. A token of
// another kind is InvalidArgument; a stale one, Aborted.
func (t lookupTable) checkEtag(version time.Time, token *string) error {
	if token == nil {
		return nil
	}
	sent, err := etag.DecodeVersion(t.kind, *token)
	if err != nil {
		return invalid("etag is not a %s etag", t.noun)
	}
	if !sent.Equal(version.Truncate(time.Microsecond)) {
		return connect.NewError(connect.CodeAborted, fmt.Errorf("the %s has changed since the etag was read", t.noun))
	}
	return nil
}

// typeID returns the internal ID of the land use type with publicID. An
// unknown type is InvalidArgument: it's the caller's value (plan, finding 12).
func typeID(ctx context.Context, tx pgx.Tx, publicID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT land_use_type_id FROM core.land_use_types WHERE public_id = $1::uuid`, publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, invalid("land_use_type_id %s names no land use type", publicID)
	}
	return id, err
}

// columns turns the fields into column values: a trimmed name, and a type's
// internal ID. Only the fields in named are returned; nil clears a column.
func columns(ctx context.Context, tx pgx.Tx, f lookupFields, named map[string]bool) (map[string]any, error) {
	cols := map[string]any{}
	if named["name"] {
		name, err := trimName(ctx, tx, *f.name)
		if err != nil {
			return nil, err
		}
		cols["name"] = name
	}
	if named["code"] {
		cols["code"] = f.code
	}
	if named["description"] {
		cols["description"] = f.description
	}
	if named["land_use_type_id"] {
		if f.typeID == nil {
			cols["land_use_type_id"] = nil
		} else {
			id, err := typeID(ctx, tx, *f.typeID)
			if err != nil {
				return nil, err
			}
			cols["land_use_type_id"] = id
		}
	}
	return cols, nil
}

// setNames lists the fields that are set, as a mask for a create.
func setNames(f lookupFields) map[string]bool {
	return map[string]bool{
		"name":             f.name != nil,
		"code":             f.code != nil,
		"description":      f.description != nil,
		"land_use_type_id": f.typeID != nil,
	}
}

// create inserts a row with the set fields and legacyID, and returns its
// internal ID.
func (t lookupTable) create(ctx context.Context, tx pgx.Tx, f lookupFields, legacyID *string, traceID string) (int64, error) {
	cols, err := columns(ctx, tx, f, setNames(f))
	if err != nil {
		return 0, err
	}
	if err := t.checkNameFree(ctx, tx, cols["name"].(string), 0); err != nil {
		return 0, err
	}
	names := []string{"legacy_id", "trace_id"}
	args := []any{legacyID, traceID}
	for _, c := range []string{"name", "code", "description", "land_use_type_id"} {
		if v, ok := cols[c]; ok {
			names = append(names, c)
			args = append(args, v)
		}
	}
	params := make([]string, len(args))
	for i := range args {
		params[i] = fmt.Sprintf("$%d", i+1)
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO `+t.table+` (`+strings.Join(names, ", ")+`)
		VALUES (`+strings.Join(params, ", ")+`) RETURNING `+t.idCol, args...).Scan(&id)
	return id, err
}

// correct locks a row, checks the etag, and overwrites the masked fields.
// It returns the row's internal ID.
func (t lookupTable) correct(ctx context.Context, tx pgx.Tx, publicID string, f lookupFields, named map[string]bool, token *string, traceID string) (int64, error) {
	id, _, version, err := t.lock(ctx, tx, publicID)
	if err != nil {
		return 0, err
	}
	if err := t.checkEtag(version, token); err != nil {
		return 0, err
	}
	cols, err := columns(ctx, tx, f, named)
	if err != nil {
		return 0, err
	}
	if name, ok := cols["name"]; ok {
		if err := t.checkNameFree(ctx, tx, name.(string), id); err != nil {
			return 0, err
		}
	}
	sets := []string{"trace_id = $2"}
	args := []any{id, traceID}
	for _, c := range []string{"name", "code", "description", "land_use_type_id"} {
		if v, ok := cols[c]; ok {
			args = append(args, v)
			sets = append(sets, fmt.Sprintf("%s = $%d", c, len(args)))
		}
	}
	_, err = tx.Exec(ctx, `UPDATE `+t.table+` SET `+strings.Join(sets, ", ")+` WHERE `+t.idCol+` = $1`, args...)
	return id, err
}

// delete locks a row, checks the etag, and deletes it while nothing refers
// to it.
func (t lookupTable) delete(ctx context.Context, tx pgx.Tx, publicID string, token *string) error {
	id, name, version, err := t.lock(ctx, tx, publicID)
	if err != nil {
		return err
	}
	if err := t.checkEtag(version, token); err != nil {
		return err
	}
	if err := rowReferrers(ctx, tx, fmt.Sprintf("delete %s %q", t.noun, name), t.groups, id); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM `+t.table+` WHERE `+t.idCol+` = $1`, id)
	return err
}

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

func checkLegacyID(id *string) error {
	if id == nil {
		return nil
	}
	return checkLen("legacy_id", *id, maxLegacyIDLen)
}

// write runs fn in a transaction through inTx, mapping the tables'
// constraint violations (landUseConstraintError).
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
		if cErr := landUseConstraintError(err); cErr != nil {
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
		id, err := landUses.create(ctx, tx, f, req.Msg.LegacyId, traceID)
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
		id, err := landUseTypes.create(ctx, tx, f, req.Msg.LegacyId, traceID)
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

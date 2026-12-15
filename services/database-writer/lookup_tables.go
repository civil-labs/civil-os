package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/civil-labs/civil-os/internal/etag"
)

// Writes to reference tables without legal time: land uses and their types
// (docs/archive/land-use-writes/spec.md), improvement types
// (docs/archive/improvement-type-writes/spec.md), affordance types
// (docs/archive/affordance-type-writes/spec.md), and neighborhoods and their
// definitions (docs/archive/neighborhood-writes/spec.md). Each table is a
// lookupTable; its server converts the request's fields and reads the row
// back.

// Limits from the spec, in characters. A name's limit counts it trimmed.
const (
	maxNameLen        = 200
	maxCodeLen        = 50
	maxDescriptionLen = 2000
	maxLegacyIDLen    = 1000
)

// lookupTable is a reference table without history, with what its writes
// need to know.
type lookupTable struct {
	noun   string // in messages: "land use", "improvement type"
	table  string
	idCol  string
	kind   etag.Kind
	idKey  string // the request's ID field, for logs
	groups []referrerGroup
	// scope, when set, is the column names are unique within: a
	// neighborhood's name need only be free in its own definition
	// (docs/archive/neighborhood-writes/plan.md, finding 6). Every row of a
	// scoped table has a scope value, fixed for its life.
	scope string
	// beforeCorrect, when set, runs in correct after the lock and etag
	// check and before the update, with the row's internal ID and the
	// column values to be written. Affordance types check requires_zoning
	// with it.
	beforeCorrect func(ctx context.Context, tx pgx.Tx, id int64, cols map[string]any) error
}

// lookupFields are the writable columns the reference tables share, and,
// for a land use, its type, and for an affordance type, requires_zoning.
type lookupFields struct {
	name, code, description *string
	typeID                  *string // land uses only
	requiresZoning          *bool   // affordance types only
}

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
		if err := checkLen("name", *f.name, maxNameLen); err != nil {
			return err
		}
	}
	if f.code != nil {
		if err := checkLen("code", *f.code, maxCodeLen); err != nil {
			return err
		}
	}
	if f.description != nil {
		if err := checkLen("description", *f.description, maxDescriptionLen); err != nil {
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
	if named["requires_zoning"] && f.requiresZoning == nil {
		return f, invalid("requires_zoning is in update_mask but unset: requires_zoning can't be cleared")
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
	if named["requires_zoning"] {
		out.requiresZoning = f.requiresZoning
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
	return trimmed, checkLen("name", trimmed, maxNameLen)
}

// nameFreeSQL selects a row holding a name ($1) other than the row $2, in
// the scope $3 when t is scoped.
func (t lookupTable) nameFreeSQL() string {
	q := `
		SELECT public_id::text, name FROM ` + t.table + `
		WHERE core.normalize_name(name) = core.normalize_name($1) AND ` + t.idCol + ` <> $2`
	if t.scope != "" {
		q += ` AND ` + t.scope + ` = $3`
	}
	return q
}

// checkNameFree fails with AlreadyExists, naming the holder, when another row
// of t, in scopeID when t is scoped, has a name that normalizes like name.
// except is the row being corrected, or 0. The unique index is the backstop
// for a concurrent write (docs/archive/land-use-writes/plan.md, finding 9).
func (t lookupTable) checkNameFree(ctx context.Context, tx pgx.Tx, name string, except, scopeID int64) error {
	args := []any{name, except}
	if t.scope != "" {
		args = append(args, scopeID)
	}
	var holderID, holderName string
	err := tx.QueryRow(ctx, t.nameFreeSQL(), args...).Scan(&holderID, &holderName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return connect.NewError(connect.CodeAlreadyExists, fmt.Errorf(
		"the name %q is already used by %s %s (%q)", name, t.noun, holderID, holderName))
}

// lockedRow is a row lock returns.
type lockedRow struct {
	id      int64
	name    string
	version time.Time
	scopeID int64 // 0 when the table isn't scoped
}

// lockSQL locks the row with public ID $1 and selects what lockedRow holds.
func (t lookupTable) lockSQL() string {
	scope := "0::bigint"
	if t.scope != "" {
		scope = t.scope
	}
	return `
		SELECT ` + t.idCol + `, name, system_updated_at, ` + scope + ` FROM ` + t.table + `
		WHERE public_id = $1::uuid FOR UPDATE`
}

// lock locks a row and returns it. An unknown row is NotFound.
func (t lookupTable) lock(ctx context.Context, tx pgx.Tx, publicID string) (lockedRow, error) {
	var r lockedRow
	err := tx.QueryRow(ctx, t.lockSQL(), publicID).Scan(&r.id, &r.name, &r.version, &r.scopeID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = connect.NewError(connect.CodeNotFound, fmt.Errorf("%s %s not found", t.noun, publicID))
	}
	return r, err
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
	if named["requires_zoning"] {
		cols["requires_zoning"] = *f.requiresZoning // masked() refuses nil
	}
	return cols, nil
}

// lookupColumns are the writable columns, in the order create and correct
// write them.
var lookupColumns = []string{"name", "code", "description", "land_use_type_id", "requires_zoning"}

// setNames lists the fields that are set, as a mask for a create.
func setNames(f lookupFields) map[string]bool {
	return map[string]bool{
		"name":             f.name != nil,
		"code":             f.code != nil,
		"description":      f.description != nil,
		"land_use_type_id": f.typeID != nil,
		"requires_zoning":  f.requiresZoning != nil,
	}
}

// insertSQL inserts a row with cols, legacyID and traceID, and scopeID when
// t is scoped, returning its internal ID. It returns the statement and its
// arguments.
func (t lookupTable) insertSQL(cols map[string]any, legacyID *string, traceID string, scopeID int64) (string, []any) {
	names := []string{"legacy_id", "trace_id"}
	args := []any{legacyID, traceID}
	if t.scope != "" {
		names = append(names, t.scope)
		args = append(args, scopeID)
	}
	for _, c := range lookupColumns {
		if v, ok := cols[c]; ok {
			names = append(names, c)
			args = append(args, v)
		}
	}
	params := make([]string, len(args))
	for i := range args {
		params[i] = fmt.Sprintf("$%d", i+1)
	}
	return `INSERT INTO ` + t.table + ` (` + strings.Join(names, ", ") + `)
		VALUES (` + strings.Join(params, ", ") + `) RETURNING ` + t.idCol, args
}

// create inserts a row with the set fields and legacyID, in scopeID when t
// is scoped (0 otherwise), and returns its internal ID.
func (t lookupTable) create(ctx context.Context, tx pgx.Tx, f lookupFields, legacyID *string, traceID string, scopeID int64) (int64, error) {
	cols, err := columns(ctx, tx, f, setNames(f))
	if err != nil {
		return 0, err
	}
	if err := t.checkNameFree(ctx, tx, cols["name"].(string), 0, scopeID); err != nil {
		return 0, err
	}
	q, args := t.insertSQL(cols, legacyID, traceID, scopeID)
	var id int64
	err = tx.QueryRow(ctx, q, args...).Scan(&id)
	return id, err
}

// correct locks a row, checks the etag, and overwrites the masked fields.
// It returns the row's internal ID.
func (t lookupTable) correct(ctx context.Context, tx pgx.Tx, publicID string, f lookupFields, named map[string]bool, token *string, traceID string) (int64, error) {
	row, err := t.lock(ctx, tx, publicID)
	if err != nil {
		return 0, err
	}
	id := row.id
	if err := t.checkEtag(row.version, token); err != nil {
		return 0, err
	}
	cols, err := columns(ctx, tx, f, named)
	if err != nil {
		return 0, err
	}
	if name, ok := cols["name"]; ok {
		if err := t.checkNameFree(ctx, tx, name.(string), id, row.scopeID); err != nil {
			return 0, err
		}
	}
	if t.beforeCorrect != nil {
		if err := t.beforeCorrect(ctx, tx, id, cols); err != nil {
			return 0, err
		}
	}
	sets := []string{"trace_id = $2"}
	args := []any{id, traceID}
	for _, c := range lookupColumns {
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
	row, err := t.lock(ctx, tx, publicID)
	if err != nil {
		return err
	}
	if err := t.checkEtag(row.version, token); err != nil {
		return err
	}
	if err := rowReferrers(ctx, tx, fmt.Sprintf("delete %s %q", t.noun, row.name), t.groups, row.id); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `DELETE FROM `+t.table+` WHERE `+t.idCol+` = $1`, row.id)
	return err
}

func checkLegacyID(id *string) error {
	if id == nil {
		return nil
	}
	return checkLen("legacy_id", *id, maxLegacyIDLen)
}

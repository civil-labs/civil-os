package main

import (
	"errors"
	"fmt"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"
)

// Postgres SQLSTATEs the writer maps to Connect codes.
const (
	// check_violation, e.g. properties_size_limit.
	pgCheckViolation = "23514"
	// foreign_key_violation.
	pgForeignKeyViolation = "23503"
)

// fkAddressAreaCountry ties an address's area to its country
// (docs/archive/address-area-country-constraint/spec.md). The writer checks
// the same rule first, so a violation means a loader changed an area's
// country while the write ran.
const fkAddressAreaCountry = "fk_country_id_administrative_area_id"

// constraintError maps a database error that a caller's values caused to
// InvalidArgument: any check violation, and a violation of
// fkAddressAreaCountry. Other foreign-key violations mean a bug, so they and
// every other error give nil, for the caller to log and report as Internal.
func constraintError(err error) *connect.Error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return nil
	}
	switch {
	case pgErr.Code == pgCheckViolation,
		pgErr.Code == pgForeignKeyViolation && pgErr.ConstraintName == fkAddressAreaCountry:
		return connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("value rejected by database constraint %q", pgErr.ConstraintName))
	}
	return nil
}

// constraintRule maps one constraint's violations, by a reference table
// write, to a Connect error. Table is checked for foreign keys only: index
// names are unique per schema, but fk_* names repeat across tables.
type constraintRule struct {
	sqlstate, table, constraint string
	code                        connect.Code
	msg                         string
}

// The reference tables' constraints (docs/archive/land-use-writes/spec.md,
// Errors). The writer checks names and references first, so these fire only
// when a concurrent write got in between:
//   - a unique violation on a name or legacy_id is AlreadyExists. The
//     transaction is aborted, so the holder can't be named;
//   - a foreign-key violation is FailedPrecondition: a record began
//     referring to a row being deleted, or a land use type was deleted while
//     a land use was given it.
var lookupConstraintRules = []constraintRule{
	{pgUniqueViolation, "", "idx_land_uses_name_unique", connect.CodeAlreadyExists, "the name normalizes like one already in use"},
	{pgUniqueViolation, "", "idx_land_use_types_name_unique", connect.CodeAlreadyExists, "the name normalizes like one already in use"},
	{pgUniqueViolation, "", "idx_land_uses_legacy_id", connect.CodeAlreadyExists, "legacy_id is already in use"},
	{pgUniqueViolation, "", "idx_land_use_types_legacy_id", connect.CodeAlreadyExists, "legacy_id is already in use"},
	// A parcel has the land use.
	{pgForeignKeyViolation, "parcel_attributes", "fk_land_use_id", connect.CodeFailedPrecondition, "a parcel began referring to the land use during the delete"},
	// A land use has the type.
	{pgForeignKeyViolation, "land_uses", "fk_land_use_type_id", connect.CodeFailedPrecondition, "the land use type was deleted, or a land use began referring to it, during the write"},
	// Improvement types (docs/archive/improvement-type-writes/spec.md, Errors).
	{pgUniqueViolation, "", "idx_improvement_types_name_unique", connect.CodeAlreadyExists, "the name normalizes like one already in use"},
	{pgUniqueViolation, "", "idx_improvement_types_legacy_id", connect.CodeAlreadyExists, "legacy_id is already in use"},
	// An improvement has the type.
	{pgForeignKeyViolation, "improvement_attributes", "fk_improvement_type_id", connect.CodeFailedPrecondition, "an improvement began referring to the improvement type during the delete"},
	// Affordance types (docs/archive/affordance-type-writes/spec.md, Errors).
	{pgUniqueViolation, "", "idx_affordance_types_name_unique", connect.CodeAlreadyExists, "the name normalizes like one already in use"},
	{pgUniqueViolation, "", "idx_affordance_types_legacy_id", connect.CodeAlreadyExists, "legacy_id is already in use"},
	// A parcel affordance has the type.
	{pgForeignKeyViolation, "parcel_affordances", "fk_affordance_type_id", connect.CodeFailedPrecondition, "a parcel affordance began referring to the affordance type during the delete"},
	// A zoning-less affordance of the type exists. The writer checks first
	// under the same advisory lock, so this is a backstop; it must map here,
	// or constraintError would make the check violation InvalidArgument
	// (plan, finding 6).
	{pgCheckViolation, "affordance_types", "chk_affordance_type_requires_zoning", connect.CodeFailedPrecondition, "an affordance of the type has no zoning"},
	// Neighborhoods and definitions (docs/archive/neighborhood-writes/spec.md, Errors).
	{pgUniqueViolation, "", "idx_neighborhoods_definition_name_unique", connect.CodeAlreadyExists, "the name normalizes like one already in use in the definition"},
	{pgUniqueViolation, "", "idx_neighborhood_definitions_name_unique", connect.CodeAlreadyExists, "the name normalizes like one already in use"},
	{pgUniqueViolation, "", "idx_neighborhoods_legacy_id", connect.CodeAlreadyExists, "legacy_id is already in use"},
	{pgUniqueViolation, "", "idx_neighborhood_definitions_legacy_id", connect.CodeAlreadyExists, "legacy_id is already in use"},
	// An assignment refers to the neighborhood or definition.
	{pgForeignKeyViolation, "parcel_neighborhoods", "fk_neighborhood_id", connect.CodeFailedPrecondition, "a parcel was assigned to the neighborhood during the delete"},
	{pgForeignKeyViolation, "parcel_neighborhoods", "fk_neighborhood_definition_id", connect.CodeFailedPrecondition, "a parcel was assigned under the definition during the delete"},
	// A neighborhood has the definition.
	{pgForeignKeyViolation, "neighborhoods", "fk_neighborhood_definition_id", connect.CodeFailedPrecondition, "the neighborhood definition was deleted, or a neighborhood was added to it, during the write"},
}

// lookupConstraintError maps a reference table write's constraint
// violation by lookupConstraintRules, or returns nil.
func lookupConstraintError(err error) *connect.Error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return nil
	}
	for _, r := range lookupConstraintRules {
		if pgErr.Code == r.sqlstate && pgErr.ConstraintName == r.constraint && (r.table == "" || pgErr.TableName == r.table) {
			return connect.NewError(r.code, errors.New(r.msg))
		}
	}
	return nil
}

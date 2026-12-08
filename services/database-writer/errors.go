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

// Land use constraints (docs/archive/land-use-writes/spec.md, Errors).
const (
	idxLandUsesNameUnique     = "idx_land_uses_name_unique"
	idxLandUsesLegacyID       = "idx_land_uses_legacy_id"
	idxLandUseTypesNameUnique = "idx_land_use_types_name_unique"
	idxLandUseTypesLegacyID   = "idx_land_use_types_legacy_id"
	// On parcel_attributes: a parcel has the land use.
	fkLandUseID = "fk_land_use_id"
	// On land_uses: a land use has the type.
	fkLandUseTypeID = "fk_land_use_type_id"
)

// landUseConstraintError maps a land use write's constraint violations.
// The writer checks names and references first, so these fire only when a
// concurrent write got in between:
//   - a unique violation on a name or legacy_id is AlreadyExists. The
//     transaction is aborted, so the holder can't be named;
//   - a foreign-key violation is FailedPrecondition: a parcel or land use
//     began referring to a row being deleted, or a type was deleted while
//     a land use was given it.
//
// It returns nil for any other error.
func landUseConstraintError(err error) *connect.Error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return nil
	}
	switch {
	case pgErr.Code == pgUniqueViolation && (pgErr.ConstraintName == idxLandUsesNameUnique || pgErr.ConstraintName == idxLandUseTypesNameUnique):
		return connect.NewError(connect.CodeAlreadyExists, errors.New("the name normalizes like one already in use"))
	case pgErr.Code == pgUniqueViolation && (pgErr.ConstraintName == idxLandUsesLegacyID || pgErr.ConstraintName == idxLandUseTypesLegacyID):
		return connect.NewError(connect.CodeAlreadyExists, errors.New("legacy_id is already in use"))
	case pgErr.Code == pgForeignKeyViolation && pgErr.TableName == "parcel_attributes" && pgErr.ConstraintName == fkLandUseID:
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("a parcel began referring to the land use during the delete"))
	case pgErr.Code == pgForeignKeyViolation && pgErr.TableName == "land_uses" && pgErr.ConstraintName == fkLandUseTypeID:
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("the land use type was deleted, or a land use began referring to it, during the write"))
	}
	return nil
}

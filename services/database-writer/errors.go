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

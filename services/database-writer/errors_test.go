package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"
)

// Criterion 5 (docs/archive/address-area-country-constraint/spec.md): a
// violation of the area-country key is InvalidArgument, other foreign-key
// violations aren't.
func TestConstraintError(t *testing.T) {
	pg := func(code, constraint string) error {
		return &pgconn.PgError{Code: code, ConstraintName: constraint}
	}
	for _, c := range []struct {
		name string
		err  error
		want string // constraint named in an InvalidArgument; "" for nil
	}{
		{"check violation", pg(pgCheckViolation, "properties_size_limit"), "properties_size_limit"},
		{"wrapped check violation", fmt.Errorf("insert: %w", pg(pgCheckViolation, "chk_address_attributes_area_needs_country")), "chk_address_attributes_area_needs_country"},
		{"area-country key", pg(pgForeignKeyViolation, fkAddressAreaCountry), fkAddressAreaCountry},
		{"another foreign key", pg(pgForeignKeyViolation, "fk_address_id"), ""},
		{"unique violation", pg(pgUniqueViolation, "idx_addresses_legacy_id"), ""},
		{"connect error", connect.NewError(connect.CodeNotFound, errors.New("gone")), ""},
		{"other error", errors.New("connection reset"), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := constraintError(c.err)
			if c.want == "" {
				if got != nil {
					t.Errorf("got %v; want nil", got)
				}
				return
			}
			if got == nil || got.Code() != connect.CodeInvalidArgument || !strings.Contains(got.Message(), `"`+c.want+`"`) {
				t.Errorf("got %v; want InvalidArgument naming %q", got, c.want)
			}
		})
	}
}

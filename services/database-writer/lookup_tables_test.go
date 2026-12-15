package main

import (
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestLandUseMask(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
		want  connect.Code // 0: accepted
	}{
		{"name", []string{"name"}, 0},
		{"every path", landUsePaths, 0},
		{"empty", nil, connect.CodeInvalidArgument},
		{"repeated path", []string{"code", "code"}, connect.CodeInvalidArgument},
		{"unknown path", []string{"legacy_id"}, connect.CodeInvalidArgument},
		{"a land use path on a type", []string{"land_use_type_id"}, connect.CodeInvalidArgument},
	} {
		allowed := landUsePaths
		if tc.name == "a land use path on a type" {
			allowed = landUseTypePaths
		}
		_, err := checkPaths(tc.paths, allowed)
		if got := connect.CodeOf(err); (err == nil) != (tc.want == 0) || (err != nil && got != tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestLandUseMasked(t *testing.T) {
	str := func(s string) *string { return &s }
	f := lookupFields{name: str("A"), code: str("C"), description: str("D"), typeID: str("T")}

	got, err := masked(f, map[string]bool{"code": true})
	if err != nil {
		t.Fatal(err)
	}
	if got.code == nil || got.name != nil || got.description != nil || got.typeID != nil {
		t.Errorf("unmasked fields kept: %+v", got)
	}
	// A masked field left unset clears it, except name.
	if got, err := masked(lookupFields{}, map[string]bool{"description": true}); err != nil || got.description != nil {
		t.Errorf("clearing description: %+v, %v", got, err)
	}
	if _, err := masked(lookupFields{}, map[string]bool{"name": true}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("masked name left unset: %v, want InvalidArgument", err)
	}
}

// requires_zoning is copied when masked, can't be cleared, and is listed
// for a create only when set (docs/archive/affordance-type-writes/plan.md, finding
// 7).
func TestLookupRequiresZoning(t *testing.T) {
	yes := true
	got, err := masked(lookupFields{requiresZoning: &yes}, map[string]bool{"requires_zoning": true})
	if err != nil || got.requiresZoning == nil || !*got.requiresZoning {
		t.Errorf("masked requires_zoning: %+v, %v", got, err)
	}
	if got, _ := masked(lookupFields{requiresZoning: &yes}, map[string]bool{"code": true}); got.requiresZoning != nil {
		t.Errorf("unmasked requires_zoning kept: %+v", got)
	}
	if _, err := masked(lookupFields{}, map[string]bool{"requires_zoning": true}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("masked requires_zoning left unset: %v, want InvalidArgument", err)
	}
	if setNames(lookupFields{})["requires_zoning"] {
		t.Error("setNames lists an unset requires_zoning")
	}
	if !setNames(lookupFields{requiresZoning: &yes})["requires_zoning"] {
		t.Error("setNames leaves out a set requires_zoning")
	}
}

func TestLandUseFieldChecks(t *testing.T) {
	str := func(s string) *string { return &s }
	uuid := "11000000-0000-0000-0000-000000000001"
	for _, tc := range []struct {
		name         string
		f            lookupFields
		nameRequired bool
		ok           bool
	}{
		{"name only", lookupFields{name: str("Retail")}, true, true},
		{"no name on create", lookupFields{code: str("C")}, true, false},
		{"no name on correct", lookupFields{code: str("C")}, false, true},
		{"200-rune name", lookupFields{name: str(strings.Repeat("é", 200))}, true, true},
		{"201-rune name", lookupFields{name: str(strings.Repeat("é", 201))}, true, false},
		{"empty code", lookupFields{name: str("A"), code: str("")}, true, false},
		{"51-character code", lookupFields{name: str("A"), code: str(strings.Repeat("a", 51))}, true, false},
		{"2001-character description", lookupFields{name: str("A"), description: str(strings.Repeat("a", 2001))}, true, false},
		{"type UUID", lookupFields{name: str("A"), typeID: str(uuid)}, true, true},
		{"non-UUID type", lookupFields{name: str("A"), typeID: str("RES")}, true, false},
	} {
		err := checkFields(tc.f, tc.nameRequired)
		if (err == nil) != tc.ok {
			t.Errorf("%s: got %v, want ok=%v", tc.name, err, tc.ok)
		}
		if err != nil && connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%s: got %v, want InvalidArgument", tc.name, err)
		}
	}
	if err := checkLegacyID(new(string)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("empty legacy_id: %v", err)
	}
}

func TestLookupConstraintError(t *testing.T) {
	for _, tc := range []struct {
		err  *pgconn.PgError
		want connect.Code // 0: not mapped
	}{
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_land_uses_name_unique"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_land_use_types_name_unique"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_land_uses_legacy_id"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_land_use_types_legacy_id"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "parcel_attributes", ConstraintName: "fk_land_use_id"}, connect.CodeFailedPrecondition},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "land_uses", ConstraintName: "fk_land_use_type_id"}, connect.CodeFailedPrecondition},
		// The same names on other tables, or other codes, aren't mapped.
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "improvements", ConstraintName: "fk_land_use_type_id"}, 0},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_countries_code"}, 0},
		{&pgconn.PgError{Code: pgCheckViolation, ConstraintName: "idx_land_uses_name_unique"}, 0},
	} {
		got := lookupConstraintError(fmt.Errorf("wrapped: %w", tc.err))
		if tc.want == 0 && got != nil || tc.want != 0 && (got == nil || got.Code() != tc.want) {
			t.Errorf("%s %s.%s: got %v, want %v", tc.err.Code, tc.err.TableName, tc.err.ConstraintName, got, tc.want)
		}
	}
	if lookupConstraintError(nil) != nil {
		t.Error("nil error mapped")
	}
}

func TestImprovementTypeConstraintRules(t *testing.T) {
	for _, tc := range []struct {
		err  *pgconn.PgError
		want connect.Code
	}{
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_improvement_types_name_unique"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_improvement_types_legacy_id"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "improvement_attributes", ConstraintName: "fk_improvement_type_id"}, connect.CodeFailedPrecondition},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "improvement_attributes_history", ConstraintName: "fk_improvement_type_id"}, 0},
	} {
		got := lookupConstraintError(tc.err)
		if tc.want == 0 && got != nil || tc.want != 0 && (got == nil || got.Code() != tc.want) {
			t.Errorf("%s %s.%s: got %v, want %v", tc.err.Code, tc.err.TableName, tc.err.ConstraintName, got, tc.want)
		}
	}
	if _, err := checkPaths([]string{"land_use_type_id"}, improvementTypePaths); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a land use path on an improvement type: %v", err)
	}
}

func TestAffordanceTypeConstraintRules(t *testing.T) {
	for _, tc := range []struct {
		err  *pgconn.PgError
		want connect.Code
	}{
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_affordance_types_name_unique"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_affordance_types_legacy_id"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "parcel_affordances", ConstraintName: "fk_affordance_type_id"}, connect.CodeFailedPrecondition},
		{&pgconn.PgError{Code: pgCheckViolation, TableName: "affordance_types", ConstraintName: "chk_affordance_type_requires_zoning"}, connect.CodeFailedPrecondition},
		// Not mapped: no API writes affordances yet (spec, Errors).
		{&pgconn.PgError{Code: pgCheckViolation, TableName: "parcel_affordances", ConstraintName: "chk_affordance_requires_zoning"}, 0},
	} {
		got := lookupConstraintError(tc.err)
		if tc.want == 0 && got != nil || tc.want != 0 && (got == nil || got.Code() != tc.want) {
			t.Errorf("%s %s.%s: got %v, want %v", tc.err.Code, tc.err.TableName, tc.err.ConstraintName, got, tc.want)
		}
	}
	for _, paths := range [][]string{{"land_use_type_id"}, {"legacy_id"}} {
		if _, err := checkPaths(paths, affordanceTypePaths); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("path %v on an affordance type: %v", paths, err)
		}
	}
}

// A scope narrows the name check to the row's scope, is returned by the
// lock, and is inserted by create; an unscoped table builds the SQL it
// always has (docs/archive/neighborhood-writes/plan.md, finding 6).
func TestLookupScope(t *testing.T) {
	flat := lookupTable{table: "core.things", idCol: "thing_id"}
	scoped := flat
	scoped.scope = "group_id"
	name := "North"
	cols := map[string]any{"name": name}
	legacy := "L-1"

	for _, tc := range []struct {
		name       string
		t          lookupTable
		nameFree   string // a fragment the name check has, or "" for none
		noNameFree string // a fragment it must not have
		lockScope  string
		insertCols string
		insertArgs []any
	}{
		{"unscoped", flat, "", "$3", "0::bigint FROM", "(legacy_id, trace_id, name)", []any{&legacy, "tr", name}},
		{"scoped", scoped, "AND group_id = $3", "", "group_id FROM", "(legacy_id, trace_id, group_id, name)", []any{&legacy, "tr", int64(7), name}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := tc.t.nameFreeSQL()
			if tc.nameFree != "" && !strings.Contains(q, tc.nameFree) {
				t.Errorf("name check %q lacks %q", q, tc.nameFree)
			}
			if tc.noNameFree != "" && strings.Contains(q, tc.noNameFree) {
				t.Errorf("name check %q has %q", q, tc.noNameFree)
			}
			if q := tc.t.lockSQL(); !strings.Contains(q, ", system_updated_at, "+tc.lockScope) || !strings.Contains(q, "FOR UPDATE") {
				t.Errorf("lock %q doesn't select %q", q, tc.lockScope)
			}
			q, args := tc.t.insertSQL(cols, &legacy, "tr", 7)
			if !strings.Contains(q, tc.insertCols) || !strings.Contains(q, "RETURNING thing_id") {
				t.Errorf("insert %q lacks %q", q, tc.insertCols)
			}
			if fmt.Sprint(args) != fmt.Sprint(tc.insertArgs) {
				t.Errorf("insert args = %v, want %v", args, tc.insertArgs)
			}
		})
	}
}

func TestNeighborhoodConstraintRules(t *testing.T) {
	for _, tc := range []struct {
		err  *pgconn.PgError
		want connect.Code
	}{
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_neighborhoods_definition_name_unique"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_neighborhood_definitions_name_unique"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_neighborhoods_legacy_id"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgUniqueViolation, ConstraintName: "idx_neighborhood_definitions_legacy_id"}, connect.CodeAlreadyExists},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "parcel_neighborhoods", ConstraintName: "fk_neighborhood_id"}, connect.CodeFailedPrecondition},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "parcel_neighborhoods", ConstraintName: "fk_neighborhood_definition_id"}, connect.CodeFailedPrecondition},
		{&pgconn.PgError{Code: pgForeignKeyViolation, TableName: "neighborhoods", ConstraintName: "fk_neighborhood_definition_id"}, connect.CodeFailedPrecondition},
		// Not mapped: the exclusion constraint belongs to the assignment writes.
		{&pgconn.PgError{Code: "23P01", TableName: "parcel_neighborhoods", ConstraintName: "no_overlapping_parcel_neighborhoods"}, 0},
	} {
		got := lookupConstraintError(tc.err)
		if tc.want == 0 && got != nil || tc.want != 0 && (got == nil || got.Code() != tc.want) {
			t.Errorf("%s %s.%s: got %v, want %v", tc.err.Code, tc.err.TableName, tc.err.ConstraintName, got, tc.want)
		}
	}
	for _, paths := range [][]string{{"code"}, {"legacy_id"}, {"neighborhood_definition_id"}} {
		if _, err := checkPaths(paths, neighborhoodPaths); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("path %v on a neighborhood: %v", paths, err)
		}
	}
	// A correction's masked name must be set.
	if _, _, err := checkCorrection("neighborhood_id", "00000000-0000-0000-0000-000000000001", []string{"name"}, nil); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("masked name left unset: %v", err)
	}
}

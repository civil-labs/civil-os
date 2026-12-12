//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/civil-labs/civil-os/internal/etag"
	affordancesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/affordances/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// docs/archive/affordance-type-writes/spec.md, GetAffordanceTypes and criterion 14:
// both fixture types are read with their fields and requires_zoning, and
// each carries an etag of its own kind encoding the row's
// system_updated_at.
func TestGetAffordanceTypes(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	baseZoning := tu.FixtureID(tu.AffordanceTypePrefix, 1)
	overlay := tu.FixtureID(tu.AffordanceTypePrefix, 2)

	read := func() map[string]*affordancesv1.AffordanceType {
		t.Helper()
		res, err := r.affordances.GetAffordanceTypes(ctx, connect.NewRequest(&affordancesv1.GetAffordanceTypesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetAffordanceTypes()
	}

	types := read()
	if len(types) != 2 {
		t.Fatalf("read %d types; want the 2 fixture types", len(types))
	}
	for id, want := range map[string]struct {
		name     string
		required bool
	}{baseZoning: {"Base zoning", true}, overlay: {"Overlay", false}} {
		got := types[id]
		if got.GetId() != id || got.GetName() != want.name || got.GetRequiresZoning() != want.required ||
			got.GetCode() != "" || got.GetDescription() != "" {
			t.Errorf("type %s = %v; want %s, requires_zoning %v, no code or description", id, got, want.name, want.required)
		}
	}

	for id, at := range types {
		var version time.Time
		if err := pool.QueryRow(ctx, `SELECT system_updated_at FROM core.affordance_types WHERE public_id = $1`, id).Scan(&version); err != nil {
			t.Fatal(err)
		}
		v, err := etag.DecodeVersion(etag.KindAffordanceType, at.GetEtag())
		if err != nil || !v.Equal(version.Truncate(time.Microsecond)) {
			t.Errorf("type %s: etag %q decodes to %v, %v; want %v", id, at.GetEtag(), v, err, version)
		}
		if _, err := etag.DecodeVersion(etag.KindImprovementType, at.GetEtag()); err == nil {
			t.Errorf("type %s: etag decodes as an improvement type's", id)
		}
	}

	// A code and description read back; an update gives the row a new etag,
	// and only that row.
	if _, err := pool.Exec(ctx, `UPDATE core.affordance_types SET code = 'OV', description = 'An overlay' WHERE public_id = $1`, overlay); err != nil {
		t.Fatal(err)
	}
	after := read()
	if got := after[overlay]; got.GetCode() != "OV" || got.GetDescription() != "An overlay" {
		t.Errorf("after the update, Overlay = %v", got)
	}
	for id, at := range after {
		if changed := at.GetEtag() != types[id].GetEtag(); changed != (id == overlay) {
			t.Errorf("type %s: etag changed = %v after updating Overlay", id, changed)
		}
	}
}

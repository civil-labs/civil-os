//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/civil-labs/civil-os/internal/etag"
	landusesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/landuses/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// docs/archive/land-use-writes/spec.md, Etag and criterion 11: every LandUse and
// LandUseType read carries an etag of its own kind, encoding the row's
// system_updated_at.
func TestLandUseEtags(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)

	read := func() (map[string]*landusesv1.LandUse, map[string]*landusesv1.LandUseType) {
		t.Helper()
		lu, err := r.landUses.GetLandUses(ctx, connect.NewRequest(&landusesv1.GetLandUsesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		lut, err := r.landUses.GetLandUseTypes(ctx, connect.NewRequest(&landusesv1.GetLandUseTypesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return lu.Msg.GetLandUses(), lut.Msg.GetLandUseTypes()
	}
	versions := func(table string) map[string]time.Time {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT public_id::text, system_updated_at FROM core.`+table)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := map[string]time.Time{}
		for rows.Next() {
			var id string
			var v time.Time
			if err := rows.Scan(&id, &v); err != nil {
				t.Fatal(err)
			}
			out[id] = v.Truncate(time.Microsecond)
		}
		return out
	}
	check := func(what, id, token string, kind, other etag.Kind, want time.Time) {
		t.Helper()
		v, err := etag.DecodeVersion(kind, token)
		if err != nil || !v.Equal(want) {
			t.Errorf("%s %s: etag %q decodes to %v, %v; want %v", what, id, token, v, err, want)
		}
		if _, err := etag.DecodeVersion(other, token); err == nil {
			t.Errorf("%s %s: etag %q decodes as the other kind", what, id, token)
		}
	}

	landUses, types := read()
	luVersions, typeVersions := versions("land_uses"), versions("land_use_types")
	if len(landUses) != len(luVersions) || len(types) != len(typeVersions) {
		t.Fatalf("read %d land uses and %d types; the tables hold %d and %d",
			len(landUses), len(types), len(luVersions), len(typeVersions))
	}
	for id, lu := range landUses {
		check("land use", id, lu.GetEtag(), etag.KindLandUse, etag.KindLandUseType, luVersions[id])
	}
	for id, lut := range types {
		check("land use type", id, lut.GetEtag(), etag.KindLandUseType, etag.KindLandUse, typeVersions[id])
	}

	// An update gives the row a new etag. Updating a type doesn't change its
	// land uses' etags, though their type name changes.
	retail, commercial := tu.FixtureID(tu.LandUsePrefix, 2), tu.FixtureID(tu.LandUseTypePrefix, 2)
	if _, err := pool.Exec(ctx, `UPDATE core.land_uses SET name = name WHERE public_id = $1`, retail); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE core.land_use_types SET name = 'Commercial uses' WHERE public_id = $1`, commercial); err != nil {
		t.Fatal(err)
	}
	afterUses, afterTypes := read()
	if afterUses[retail].GetEtag() == landUses[retail].GetEtag() {
		t.Error("updating a land use left its etag unchanged")
	}
	if afterTypes[commercial].GetEtag() == types[commercial].GetEtag() {
		t.Error("updating a land use type left its etag unchanged")
	}
	for id, lu := range afterUses {
		if id != retail && lu.GetEtag() != landUses[id].GetEtag() {
			t.Errorf("land use %s: etag changed without an update to it", id)
		}
	}
	if got := afterUses[retail].GetLandUseTypeName(); got != "Commercial uses" {
		t.Errorf("Retail's type name = %q after renaming its type", got)
	}
}

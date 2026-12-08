//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/civil-labs/civil-os/internal/etag"
	improvementsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/improvements/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// docs/archive/improvement-type-writes/spec.md, Etag and criterion 9: every
// ImprovementType read carries an etag of its own kind, encoding the row's
// system_updated_at.
func TestImprovementTypeEtags(t *testing.T) {
	ctx := context.Background()
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)

	read := func() map[string]*improvementsv1.ImprovementType {
		t.Helper()
		res, err := r.improvements.GetImprovementTypes(ctx, connect.NewRequest(&improvementsv1.GetImprovementTypesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetImprovementTypes()
	}

	rows, err := pool.Query(ctx, `SELECT public_id::text, system_updated_at FROM core.improvement_types`)
	if err != nil {
		t.Fatal(err)
	}
	versions := map[string]time.Time{}
	for rows.Next() {
		var id string
		var v time.Time
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		versions[id] = v.Truncate(time.Microsecond)
	}
	rows.Close()

	types := read()
	if len(types) != len(versions) || len(types) == 0 {
		t.Fatalf("read %d types; the table holds %d", len(types), len(versions))
	}
	for id, it := range types {
		v, err := etag.DecodeVersion(etag.KindImprovementType, it.GetEtag())
		if err != nil || !v.Equal(versions[id]) {
			t.Errorf("type %s: etag %q decodes to %v, %v; want %v", id, it.GetEtag(), v, err, versions[id])
		}
		if _, err := etag.DecodeVersion(etag.KindLandUseType, it.GetEtag()); err == nil {
			t.Errorf("type %s: etag decodes as a land use type's", id)
		}
	}

	// An update gives the row a new etag, and only that row.
	retail := tu.FixtureID(tu.ImprovementTypePrefix, 2)
	if _, err := pool.Exec(ctx, `UPDATE core.improvement_types SET name = name WHERE public_id = $1`, retail); err != nil {
		t.Fatal(err)
	}
	for id, it := range read() {
		if changed := it.GetEtag() != types[id].GetEtag(); changed != (id == retail) {
			t.Errorf("type %s: etag changed = %v after updating %s", id, changed, retail)
		}
	}
}

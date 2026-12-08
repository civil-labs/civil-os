//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the legal bounds and etags on parcel reads, parcels without
// geometry, and GetParcelGeometriesByParcelId (docs/archive/parcel-writes/spec.md,
// acceptance criterion 10).

// rowVersion reads the system_updated_at of parcel n's row in table (a
// parcel timeline) starting at from (nil: unbounded below).
func rowVersion(t *testing.T, pool *pgxpool.Pool, table string, n int, from *time.Time) time.Time {
	t.Helper()
	var v time.Time
	err := pool.QueryRow(context.Background(), `
		SELECT x.system_updated_at
		FROM `+table+` x JOIN core.parcels p USING (parcel_id)
		WHERE p.public_id = $1 AND lower(x.legal_valid_range) IS NOT DISTINCT FROM $2`,
		tu.ParcelID(n), from).Scan(&v)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// bounded is the part of ParcelDetails and ParcelGeometry checkBounds reads.
type bounded interface {
	GetLegalValidFrom() *timestamppb.Timestamp
	GetLegalValidTo() *timestamppb.Timestamp
	GetEtag() string
}

// checkBounds checks a row's bounds, and that its etag, of kind, names the
// row starting at from with version.
func checkBounds(t *testing.T, label string, kind etag.Kind, r bounded, from, to *time.Time, version time.Time) {
	t.Helper()
	gotFrom, gotTo := r.GetLegalValidFrom(), r.GetLegalValidTo()
	switch {
	case from == nil && gotFrom != nil:
		t.Errorf("%s: legal_valid_from = %v, want unset", label, gotFrom.AsTime())
	case from != nil && (gotFrom == nil || !gotFrom.AsTime().Equal(*from)):
		t.Errorf("%s: legal_valid_from = %v, want %v", label, gotFrom, *from)
	}
	switch {
	case to == nil && gotTo != nil:
		t.Errorf("%s: legal_valid_to = %v, want unset", label, gotTo.AsTime())
	case to != nil && (gotTo == nil || !gotTo.AsTime().Equal(*to)):
		t.Errorf("%s: legal_valid_to = %v, want %v", label, gotTo, *to)
	}
	etagFrom, etagVersion, err := etag.Decode(kind, r.GetEtag())
	if err != nil {
		t.Fatalf("%s: etag %q: %v", label, r.GetEtag(), err)
	}
	if (etagFrom == nil) != (from == nil) || (from != nil && !etagFrom.Equal(*from)) {
		t.Errorf("%s: etag names the row starting %v, want %v", label, etagFrom, from)
	}
	if !etagVersion.Equal(version) {
		t.Errorf("%s: etag version %v, want %v", label, etagVersion, version)
	}
}

func TestParcelBoundsAndEtags(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	n := tu.HistoricalParcel
	id := tu.ParcelID(n)
	change := tu.GeometryChange // parcel 1's attributes change then too
	early := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)

	now := parcelDetails(t, r, nil, n)[id]
	checkBounds(t, "parcel 1 now", etag.KindParcelAttributes, now, &change, nil,
		rowVersion(t, pool, "core.parcel_attributes", n, &change))
	then := parcelDetails(t, r, &early, n)[id]
	checkBounds(t, "parcel 1 at 2021", etag.KindParcelAttributes, then, &fixtureStart, &change,
		rowVersion(t, pool, "core.parcel_attributes", n, &fixtureStart))
	if now.GetEtag() == then.GetEtag() {
		t.Errorf("both rows have etag %q", now.GetEtag())
	}

	// An update to the current row changes its etag, through the history
	// trigger, and leaves the earlier row's alone.
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.parcel_attributes pa SET frontage_m = 99
		FROM core.parcels p
		WHERE p.parcel_id = pa.parcel_id AND p.public_id = $1 AND lower(pa.legal_valid_range) = $2`,
		id, change); err != nil {
		t.Fatal(err)
	}
	after := parcelDetails(t, r, nil, n)[id]
	if after.GetEtag() == now.GetEtag() {
		t.Errorf("current etag unchanged by an update: %q", after.GetEtag())
	}
	checkBounds(t, "parcel 1 now, updated", etag.KindParcelAttributes, after, &change, nil,
		rowVersion(t, pool, "core.parcel_attributes", n, &change))
	if got := parcelDetails(t, r, &early, n)[id].GetEtag(); got != then.GetEtag() {
		t.Errorf("2021 etag changed from %q to %q by an update to the current row", then.GetEtag(), got)
	}
}

// A row unbounded below has no legal_valid_from, and its etag says so
// (docs/archive/address-writes/plan.md, finding 3).
func TestParcelUnboundedStart(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	n := 3
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.parcel_attributes pa SET legal_valid_range = tstzrange(NULL, NULL)
		FROM core.parcels p
		WHERE p.parcel_id = pa.parcel_id AND p.public_id = $1`, tu.ParcelID(n)); err != nil {
		t.Fatal(err)
	}
	r := startReaderOn(t, pool)

	p := parcelDetails(t, r, nil, n)[tu.ParcelID(n)]
	if p == nil {
		t.Fatal("parcel 3 missing with an unbounded row")
	}
	checkBounds(t, "parcel 3 unbounded", etag.KindParcelAttributes, p, nil, nil,
		rowVersion(t, pool, "core.parcel_attributes", n, nil))
}

// Parcel 21 has no geometry. It's returned by the details read, with no
// feature ID, but still has no extent.
func TestParcelWithoutGeometry(t *testing.T) {
	r := startReader(t)
	id := tu.ParcelID(tu.NoGeometryParcel)

	p := parcelDetails(t, r, nil, tu.NoGeometryParcel)[id]
	if p == nil {
		t.Fatal("parcel 21 missing from GetParcelsWithImprovementSummaryByParcelId")
	}
	if p.FeatureId != nil {
		t.Errorf("parcel 21 feature_id = %d, want unset", p.GetFeatureId())
	}
	if p.GetAddressId() != tu.AddressID(2) || p.GetEtag() == "" {
		t.Errorf("parcel 21 = %v, want address 2 and an etag", p)
	}
	if got := extents(t, r, nil, tu.NoGeometryParcel); len(got) != 0 {
		t.Errorf("parcel 21 has extents %v", got)
	}
}

func geometries(t *testing.T, r readerClients, at *time.Time, ns ...int) map[string]*parcelsv1.ParcelGeometry {
	t.Helper()
	req := &parcelsv1.GetParcelGeometriesByParcelIdRequest{ParcelIds: ids(tu.ParcelPrefix, ns...)}
	if at != nil {
		req.LegalAsOf = timestamppb.New(*at)
	}
	res, err := r.parcels.GetParcelGeometriesByParcelId(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg.Geometries
}

// sameShape reports whether the GeoJSON shape equals parcel n's stored
// geometry at t. Shapes are compared in the database, not as text.
func sameShape(t *testing.T, pool *pgxpool.Pool, geoJSON string, n int, at time.Time) bool {
	t.Helper()
	var ok bool
	err := pool.QueryRow(context.Background(), `
		SELECT extensions.ST_Equals(extensions.ST_SetSRID(extensions.ST_GeomFromGeoJSON($1), 4326), g.geom_web)
		FROM geo.parcel_geometry g JOIN core.parcels p USING (parcel_id)
		WHERE p.public_id = $2 AND g.legal_valid_range @> $3::timestamptz`,
		geoJSON, tu.ParcelID(n), at).Scan(&ok)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestParcelGeometries(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	n := tu.RedrawnParcel
	id := tu.ParcelID(n)
	change := tu.GeometryChange
	early := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)

	now := geometries(t, r, nil, n, tu.NoGeometryParcel, tu.VoidedParcel)
	if len(now) != 1 || now[id] == nil {
		t.Fatalf("geometries now = %v, want parcel 9 only (not 21 or voided 20)", sortedKeys(now))
	}
	g := now[id]
	if g.GetParcelId() != id || g.GetFeatureId() != tu.ParcelFeatureID(n) {
		t.Errorf("parcel 9 now = %s feature %d, want feature %d", g.GetParcelId(), g.GetFeatureId(), tu.ParcelFeatureID(n))
	}
	if g.LegalGeometry != nil || g.LocalSrid != nil {
		t.Errorf("parcel 9 has legal geometry %v in SRID %v, want none", g.LegalGeometry, g.LocalSrid)
	}
	if !sameShape(t, pool, g.GetWebGeometry(), n, time.Now()) {
		t.Errorf("parcel 9's shape now %s isn't the stored one", g.GetWebGeometry())
	}
	checkBounds(t, "parcel 9 now", etag.KindParcelGeometry, g, &change, nil,
		rowVersion(t, pool, "geo.parcel_geometry", n, &change))

	e := geometries(t, r, &early, n)[id]
	if e.GetFeatureId() != tu.RedrawnParcelEarlierFeature {
		t.Errorf("parcel 9 at 2021 feature = %d, want %d", e.GetFeatureId(), tu.RedrawnParcelEarlierFeature)
	}
	if !sameShape(t, pool, e.GetWebGeometry(), n, early) {
		t.Errorf("parcel 9's shape at 2021 %s isn't the stored one", e.GetWebGeometry())
	}
	checkBounds(t, "parcel 9 at 2021", etag.KindParcelGeometry, e, &fixtureStart, &change,
		rowVersion(t, pool, "geo.parcel_geometry", n, &fixtureStart))

	// A geometry etag is of its own kind: it isn't an attribute etag, though
	// parcel 9's attribute and geometry rows may share a version.
	if _, _, err := etag.Decode(etag.KindParcelAttributes, g.GetEtag()); err == nil {
		t.Error("a geometry etag decodes as an attribute etag")
	}

	// A legal shape reads back as WKT in its SRID.
	if _, err := pool.Exec(context.Background(), `
		UPDATE geo.parcel_geometry g
		SET geom_legal = extensions.ST_Transform(g.geom_web, 3857), local_srid = 3857
		FROM core.parcels p
		WHERE p.parcel_id = g.parcel_id AND p.public_id = $1 AND lower(g.legal_valid_range) = $2`,
		id, change); err != nil {
		t.Fatal(err)
	}
	legal := geometries(t, r, nil, n)[id]
	if legal.GetLocalSrid() != 3857 || len(legal.GetLegalGeometry()) < len("MULTIPOLYGON") ||
		legal.GetLegalGeometry()[:len("MULTIPOLYGON")] != "MULTIPOLYGON" {
		t.Errorf("parcel 9 legal geometry %q in SRID %d, want a MULTIPOLYGON in 3857",
			legal.GetLegalGeometry(), legal.GetLocalSrid())
	}
	if legal.GetEtag() == g.GetEtag() {
		t.Error("geometry etag unchanged by an update")
	}
}

//go:build integration

package main

import (
	"context"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	neighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for docs/archive/neighborhoods-api-fixes/spec.md and
// docs/archive/neighborhood-writes/spec.md: every definition is dated, and each
// neighborhood belongs to one definition.

// beforeNeighborhoodChange is a legal time when parcel 10 is still South
// under definition 1, and parcel 6 is still assigned under definition 2.
var beforeNeighborhoodChange = time.Date(2022, 6, 1, 0, 0, 0, 0, time.UTC)

// parcelNeighborhood reads fixture parcel n under definition def (0 for none)
// at the legal time at (nil for now), by parcel ID and by feature ID, and
// returns the neighborhood ID each read gives.
func parcelNeighborhood(t *testing.T, r readerClients, n, def int, at *time.Time) (byID, byFeature string) {
	t.Helper()
	ctx := context.Background()
	var defID *string
	if def != 0 {
		id := tu.NeighborhoodDefinitionID(def)
		defID = &id
	}
	var legalAsOf *timestamppb.Timestamp
	if at != nil {
		legalAsOf = timestamppb.New(*at)
	}

	idRes, err := r.parcels.GetParcelsWithImprovementSummaryByParcelId(ctx, connect.NewRequest(&parcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{
		ParcelIds: []string{tu.ParcelID(n)}, NeighborhoodDefinitionId: defID, LegalAsOf: legalAsOf,
	}))
	if err != nil {
		t.Fatal(err)
	}
	featureRes, err := r.parcels.GetParcelsWithImprovementSummaryByFeatureId(ctx, connect.NewRequest(&parcelsv1.GetParcelsWithImprovementSummaryByFeatureIdRequest{
		FeatureIds: []int64{tu.ParcelFeatureID(n)}, NeighborhoodDefinitionId: defID, LegalAsOf: legalAsOf,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(idRes.Msg.Parcels) != 1 || len(featureRes.Msg.Parcels) != 1 {
		t.Fatalf("parcel %d: got %d parcels by ID and %d by feature, want 1 each", n, len(idRes.Msg.Parcels), len(featureRes.Msg.Parcels))
	}
	return idRes.Msg.Parcels[tu.ParcelID(n)].GetParcelDetails().GetNeighborhoodId(),
		featureRes.Msg.Parcels[tu.ParcelID(n)].GetParcelDetails().GetNeighborhoodId()
}

func TestParcelNeighborhood(t *testing.T) {
	r := startReader(t)
	districts, wards := tu.DistrictDefinition, tu.WardDefinition
	before := beforeNeighborhoodChange

	for _, tc := range []struct {
		name     string
		parcel   int
		def      int
		at       *time.Time
		wantNbhd int // 0 for unset
	}{
		{"parcel 3 under the districts", 3, districts, nil, tu.NorthNeighborhood},
		{"parcel 3 under the wards", 3, wards, nil, tu.WardANeighborhood},
		{"parcel 3 with no definition", 3, 0, nil, 0},
		{"parcel 7 is in the wards' own North", tu.WardNorthParcel, wards, nil, tu.WardNorthNeighborhood},
		{"parcel 7 is in the districts' North", tu.WardNorthParcel, districts, nil, tu.NorthNeighborhood},
		{"parcel 6's ward row has ended", tu.DatedWardParcel, wards, nil, 0},
		{"parcel 6's ward row in 2022", tu.DatedWardParcel, wards, &before, tu.WardANeighborhood},
		{"parcel 10 under the districts now", tu.NeighborhoodHistoryParcel, districts, nil, tu.NorthNeighborhood},
		{"parcel 10 under the districts in 2022", tu.NeighborhoodHistoryParcel, districts, &before, tu.SouthNeighborhood},
		{"parcel 12 has no ward", 12, wards, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := ""
			if tc.wantNbhd != 0 {
				want = tu.NeighborhoodID(tc.wantNbhd)
			}
			byID, byFeature := parcelNeighborhood(t, r, tc.parcel, tc.def, tc.at)
			if byID != want || byFeature != want {
				t.Errorf("neighborhood = %q by parcel ID, %q by feature ID, want %q", byID, byFeature, want)
			}
		})
	}
}

func TestNeighborhoodDefinitions(t *testing.T) {
	r := startReader(t)
	res, err := r.neighborhoods.GetNeighborhoodDefinitions(context.Background(), connect.NewRequest(&neighborhoodsv1.GetNeighborhoodDefinitionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for id, d := range res.Msg.NeighborhoodDefinitions {
		if d.GetId() != id || d.GetEtag() == "" {
			t.Errorf("definition keyed %s = %v", id, d)
		}
		got[id] = d.GetName()
	}
	want := map[string]string{
		tu.NeighborhoodDefinitionID(tu.DistrictDefinition): "Fixture districts",
		tu.NeighborhoodDefinitionID(tu.WardDefinition):     "Fixture wards",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("definitions = %v, want %v", got, want)
	}
}

func TestNeighborhoodsByDefinition(t *testing.T) {
	r := startReader(t)
	districts := tu.NeighborhoodDefinitionID(tu.DistrictDefinition)
	wards := tu.NeighborhoodDefinitionID(tu.WardDefinition)
	str := func(s string) *string { return &s }

	// Every neighborhood has its one definition, whatever the filter, and a
	// definition's neighborhoods include those it assigns no parcel to.
	all := map[string]string{
		tu.NeighborhoodID(tu.NorthNeighborhood):     districts,
		tu.NeighborhoodID(tu.SouthNeighborhood):     districts,
		tu.NeighborhoodID(tu.WardANeighborhood):     wards,
		tu.NeighborhoodID(tu.UnusedNeighborhood):    districts,
		tu.NeighborhoodID(tu.WardNorthNeighborhood): wards,
	}
	only := func(ns ...int) map[string]string {
		out := map[string]string{}
		for _, n := range ns {
			out[tu.NeighborhoodID(n)] = all[tu.NeighborhoodID(n)]
		}
		return out
	}

	for _, tc := range []struct {
		name   string
		filter *string
		want   map[string]string
	}{
		{"no filter", nil, all},
		{"districts", &districts, only(tu.NorthNeighborhood, tu.SouthNeighborhood, tu.UnusedNeighborhood)},
		{"wards", &wards, only(tu.WardANeighborhood, tu.WardNorthNeighborhood)},
		{"unknown definition", str(tu.MissingID), map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := r.neighborhoods.GetNeighborhoods(context.Background(), connect.NewRequest(&neighborhoodsv1.GetNeighborhoodsRequest{
				NeighborhoodDefinitionId: tc.filter,
			}))
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for id, n := range res.Msg.Neighborhoods {
				if n.GetId() != id || n.GetName() == "" || n.GetEtag() == "" {
					t.Errorf("neighborhood keyed %s = %v", id, n)
				}
				got[id] = n.GetNeighborhoodDefinitionId()
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("neighborhoods = %v, want %v", got, tc.want)
			}
		})
	}

	_, err := r.neighborhoods.GetNeighborhoods(context.Background(), connect.NewRequest(&neighborhoodsv1.GetNeighborhoodsRequest{
		NeighborhoodDefinitionId: str("definition-1"),
	}))
	if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
		t.Errorf("non-UUID definition: got %v (%v), want InvalidArgument", code, err)
	}
}

// versionEtag is the etag the writer checks for the row of table whose
// public_id is id: its system_updated_at, encoded as kind.
func versionEtag(t *testing.T, pool *pgxpool.Pool, table string, kind etag.Kind, id string) string {
	t.Helper()
	var version time.Time
	if err := pool.QueryRow(context.Background(),
		`SELECT system_updated_at FROM `+table+` WHERE public_id = $1::uuid`, id).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return etag.EncodeVersion(kind, version)
}

func TestNeighborhoodEtags(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	ctx := context.Background()

	defs, err := r.neighborhoods.GetNeighborhoodDefinitions(ctx, connect.NewRequest(&neighborhoodsv1.GetNeighborhoodDefinitionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for id, d := range defs.Msg.NeighborhoodDefinitions {
		if want := versionEtag(t, pool, "core.neighborhood_definitions", etag.KindNeighborhoodDefinition, id); d.GetEtag() != want {
			t.Errorf("definition %s etag = %q, want %q", id, d.GetEtag(), want)
		}
	}

	nbhds, err := r.neighborhoods.GetNeighborhoods(ctx, connect.NewRequest(&neighborhoodsv1.GetNeighborhoodsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if len(nbhds.Msg.Neighborhoods) != 5 {
		t.Errorf("got %d neighborhoods, want 5", len(nbhds.Msg.Neighborhoods))
	}
	for id, n := range nbhds.Msg.Neighborhoods {
		if want := versionEtag(t, pool, "core.neighborhoods", etag.KindNeighborhood, id); n.GetEtag() != want {
			t.Errorf("neighborhood %s etag = %q, want %q", id, n.GetEtag(), want)
		}
		if n.GetNeighborhoodDefinitionId() == "" {
			t.Errorf("neighborhood %s has no definition", id)
		}
	}
}

func TestParcelNeighborhoodsByParcelId(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	ctx := context.Background()
	districts := tu.NeighborhoodDefinitionID(tu.DistrictDefinition)
	wards := tu.NeighborhoodDefinitionID(tu.WardDefinition)
	at := func(year int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(year, 6, 1, 0, 0, 0, 0, time.UTC))
	}
	year := func(y int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC))
	}
	parcels := []string{tu.ParcelID(tu.DatedWardParcel), tu.ParcelID(tu.NeighborhoodHistoryParcel), tu.ParcelID(tu.VoidedParcel)}

	// row is one expected assignment: parcel n in neighborhood nbhd under
	// def, over [from, to), with to 0 for open.
	type row struct{ n, def, nbhd, from, to int }
	for _, tc := range []struct {
		name   string
		at     *timestamppb.Timestamp
		filter *string
		want   []row
	}{
		{"2022", at(2022), nil, []row{
			{tu.DatedWardParcel, tu.DistrictDefinition, tu.NorthNeighborhood, 2020, 0},
			{tu.DatedWardParcel, tu.WardDefinition, tu.WardANeighborhood, 2020, 2023},
			{tu.NeighborhoodHistoryParcel, tu.DistrictDefinition, tu.SouthNeighborhood, 2020, 2023},
		}},
		{"2024", at(2024), nil, []row{
			{tu.DatedWardParcel, tu.DistrictDefinition, tu.NorthNeighborhood, 2020, 0},
			{tu.NeighborhoodHistoryParcel, tu.DistrictDefinition, tu.NorthNeighborhood, 2023, 0},
		}},
		{"2022 under the wards", at(2022), &wards, []row{
			{tu.DatedWardParcel, tu.WardDefinition, tu.WardANeighborhood, 2020, 2023},
		}},
		{"2022 under the districts", at(2022), &districts, []row{
			{tu.DatedWardParcel, tu.DistrictDefinition, tu.NorthNeighborhood, 2020, 0},
			{tu.NeighborhoodHistoryParcel, tu.DistrictDefinition, tu.SouthNeighborhood, 2020, 2023},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := r.neighborhoods.GetParcelNeighborhoodsByParcelId(ctx, connect.NewRequest(&neighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest{
				ParcelIds: parcels, NeighborhoodDefinitionId: tc.filter, LegalAsOf: tc.at,
			}))
			if err != nil {
				t.Fatal(err)
			}
			want := make([]*neighborhoodsv1.ParcelNeighborhood, 0, len(tc.want))
			for _, w := range tc.want {
				pn := &neighborhoodsv1.ParcelNeighborhood{
					ParcelId:                 tu.ParcelID(w.n),
					NeighborhoodDefinitionId: tu.NeighborhoodDefinitionID(w.def),
					NeighborhoodId:           tu.NeighborhoodID(w.nbhd),
					LegalValidFrom:           year(w.from),
				}
				if w.to != 0 {
					pn.LegalValidTo = year(w.to)
				}
				want = append(want, pn)
			}
			// The fixture IDs sort as the parcels and definitions number.
			got := res.Msg.ParcelNeighborhoods
			if len(got) != len(want) {
				t.Fatalf("got %d rows, want %d: %v", len(got), len(want), got)
			}
			for i := range got {
				g, w := got[i], want[i]
				if g.GetParcelId() != w.ParcelId || g.GetNeighborhoodDefinitionId() != w.NeighborhoodDefinitionId ||
					g.GetNeighborhoodId() != w.NeighborhoodId ||
					!g.GetLegalValidFrom().AsTime().Equal(w.LegalValidFrom.AsTime()) ||
					(g.LegalValidTo == nil) != (w.LegalValidTo == nil) ||
					(w.LegalValidTo != nil && !g.LegalValidTo.AsTime().Equal(w.LegalValidTo.AsTime())) {
					t.Errorf("row %d = %v, want %v", i, g, w)
				}
				var version time.Time
				if err := pool.QueryRow(ctx, `
					SELECT pn.system_updated_at FROM core.parcel_neighborhoods pn
					JOIN core.parcels p ON p.parcel_id = pn.parcel_id
					JOIN core.neighborhood_definitions d ON d.neighborhood_definition_id = pn.neighborhood_definition_id
					WHERE p.public_id = $1::uuid AND d.public_id = $2::uuid AND lower(pn.legal_valid_range) = $3`,
					w.ParcelId, w.NeighborhoodDefinitionId, w.LegalValidFrom.AsTime()).Scan(&version); err != nil {
					t.Fatal(err)
				}
				from := w.LegalValidFrom.AsTime()
				if want := etag.Encode(etag.KindParcelNeighborhood, &from, version); g.GetEtag() != want {
					t.Errorf("row %d etag = %q, want %q", i, g.GetEtag(), want)
				}
			}
		})
	}

	for _, tc := range []struct {
		name string
		req  *neighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest
	}{
		{"non-UUID parcel", &neighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest{ParcelIds: []string{"parcel-1"}}},
		{"non-UUID definition", &neighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(1)}, NeighborhoodDefinitionId: func() *string { s := "definition-1"; return &s }(),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.neighborhoods.GetParcelNeighborhoodsByParcelId(ctx, connect.NewRequest(tc.req))
			if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
				t.Errorf("got %v (%v), want InvalidArgument", code, err)
			}
		})
	}
}

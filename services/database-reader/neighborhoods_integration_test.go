//go:build integration

package main

import (
	"context"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	neighborhoodsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/neighborhoods/v1"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for docs/archive/neighborhoods-api-fixes/spec.md and
// docs/neighborhood-writes/spec.md: every definition is dated, and each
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
	got := map[string][2]any{}
	for id, d := range res.Msg.NeighborhoodDefinitions {
		if d.GetId() != id {
			t.Errorf("definition keyed %s has ID %s", id, d.GetId())
		}
		got[id] = [2]any{d.GetName(), d.GetIsLegal()}
	}
	// Every definition is dated, so every one reads as legal.
	want := map[string][2]any{
		tu.NeighborhoodDefinitionID(tu.DistrictDefinition): {"Fixture districts", true},
		tu.NeighborhoodDefinitionID(tu.WardDefinition):     {"Fixture wards", true},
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

	// Every neighborhood lists its one definition, whatever the filter, and
	// a definition's neighborhoods include those it assigns no parcel to.
	all := map[string][]string{
		tu.NeighborhoodID(tu.NorthNeighborhood):     {districts},
		tu.NeighborhoodID(tu.SouthNeighborhood):     {districts},
		tu.NeighborhoodID(tu.WardANeighborhood):     {wards},
		tu.NeighborhoodID(tu.UnusedNeighborhood):    {districts},
		tu.NeighborhoodID(tu.WardNorthNeighborhood): {wards},
	}
	only := func(ns ...int) map[string][]string {
		out := map[string][]string{}
		for _, n := range ns {
			out[tu.NeighborhoodID(n)] = all[tu.NeighborhoodID(n)]
		}
		return out
	}

	for _, tc := range []struct {
		name   string
		filter *string
		want   map[string][]string
	}{
		{"no filter", nil, all},
		{"districts", &districts, only(tu.NorthNeighborhood, tu.SouthNeighborhood, tu.UnusedNeighborhood)},
		{"wards", &wards, only(tu.WardANeighborhood, tu.WardNorthNeighborhood)},
		{"unknown definition", str(tu.MissingID), map[string][]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := r.neighborhoods.GetNeighborhoods(context.Background(), connect.NewRequest(&neighborhoodsv1.GetNeighborhoodsRequest{
				NeighborhoodDefinitionId: tc.filter,
			}))
			if err != nil {
				t.Fatal(err)
			}
			got := map[string][]string{}
			for id, n := range res.Msg.Neighborhoods {
				if n.GetId() != id || n.GetName() == "" {
					t.Errorf("neighborhood keyed %s = %v", id, n)
				}
				got[id] = append([]string{}, n.GetNeighborhoodDefinitionIds()...)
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

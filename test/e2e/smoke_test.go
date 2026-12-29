//go:build e2e

// Package e2e runs smoke tests against a running compose stack:
//
//	mise run test:e2e  // starts or rebuilds the stack, then runs these tests
//
// or, without mise: docker compose up --build --wait, then
// go test -tags e2e ./test/e2e/... (with uv on PATH, for read_dataset.py).
//
// CIVIL_OS_E2E_GATEWAY_URL and CIVIL_OS_E2E_ISSUER_URL override the defaults
// (http://localhost:8080 and http://localhost:5556/dex).
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	addressesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/addresses/v1/addressesv1connect"
	affordancesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/affordances/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/affordances/v1/affordancesv1connect"
	improvementsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/improvements/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/improvements/v1/improvementsv1connect"
	instancev1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/instance/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/instance/v1/instancev1connect"
	landusesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/landuses/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/landuses/v1/landusesv1connect"
	neighborhoodsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/neighborhoods/v1/neighborhoodsv1connect"
	operationsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/operations/v1/operationsv1connect"
	parcelsv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/parcels/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/parcels/v1/parcelsv1connect"
	partiesv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/parties/v1/partiesv1connect"
	transfersv1 "github.com/civil-labs/civil-os/api/gen/go/civil/public/transfers/v1"
	"github.com/civil-labs/civil-os/api/gen/go/civil/public/transfers/v1/transfersv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Throwaway credentials from dev/dex.yaml.
const (
	clientID     = "civil-os-dev"
	clientSecret = "civil-os-dev-secret"
	username     = "dev@example.com"
	password     = "civil-os-dev-password"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

var (
	gatewayURL = env("CIVIL_OS_E2E_GATEWAY_URL", "http://localhost:8080")
	issuerURL  = env("CIVIL_OS_E2E_ISSUER_URL", "http://localhost:5556/dex")
	httpClient = &http.Client{Timeout: 15 * time.Second}
)

// waitHealthy polls the gateway's /health until it answers 200.
func waitHealthy(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		res, err := httpClient.Get(gatewayURL + "/health")
		if err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("gateway at %s not healthy (last error %v); is `docker compose up --wait` running?", gatewayURL, err)
		}
		time.Sleep(time.Second)
	}
}

// audienceScope asks Dex for a token whose aud includes civil-os
// (dev/dex.yaml's civil-os client trusts civil-os-dev).
const audienceScope = "audience:server:client_id:civil-os"

// login gets an access token for civil-os from Dex with the password grant.
func login(t *testing.T) string {
	t.Helper()
	return loginWithScope(t, "openid email profile groups "+audienceScope)
}

// loginWithScope gets an access token for scope from Dex.
func loginWithScope(t *testing.T, scope string) string {
	t.Helper()
	form := url.Values{
		"grant_type":    {"password"},
		"username":      {username},
		"password":      {password},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"scope":         {scope},
	}
	res, err := httpClient.PostForm(issuerURL+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("token request: %d %s", res.StatusCode, body)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		t.Fatalf("no access_token in the token response (%v)", err)
	}
	return tok.AccessToken
}

func authed[T any](token string, msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("Authorization", "Bearer "+token)
	return req
}

func TestSmoke(t *testing.T) {
	waitHealthy(t)
	token := login(t)
	ctx := context.Background()
	parcels := parcelsv1connect.NewParcelsServiceClient(httpClient, gatewayURL)

	t.Run("unauthenticated read is rejected", func(t *testing.T) {
		_, err := parcels.GetFrontageFtByParcelId(ctx, connect.NewRequest(&parcelsv1.GetFrontageFtByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(1)},
		}))
		if code := connect.CodeOf(err); code != connect.CodeUnauthenticated {
			t.Errorf("got %v (%v), want Unauthenticated", code, err)
		}
	})

	t.Run("a token without civil-os's audience is rejected", func(t *testing.T) {
		appOnly := loginWithScope(t, "openid email profile")
		_, err := parcels.GetFrontageFtByParcelId(ctx, authed(appOnly, &parcelsv1.GetFrontageFtByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(1)},
		}))
		if code := connect.CodeOf(err); code != connect.CodeUnauthenticated {
			t.Errorf("got %v (%v), want Unauthenticated", code, err)
		}
	})

	t.Run("search parcels by address", func(t *testing.T) {
		res, err := parcels.SearchParcelsAddresses(ctx, authed(token, &parcelsv1.SearchParcelsAddressesRequest{
			Query: "3 Fixture Way",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Msg.Hits) == 0 || res.Msg.Hits[0].GetParcelId() != tu.ParcelID(3) {
			t.Fatalf("3 Fixture Way = %v, want parcel 3 first", res.Msg.Hits)
		}
		if res.Msg.PageInfo.GetEndCursor() == "" {
			t.Error("a non-empty page has no end_cursor")
		}
	})

	t.Run("read, correct, read back", func(t *testing.T) {
		const n = 2
		id := tu.ParcelID(n)

		res, err := parcels.GetParcelsWithImprovementSummaryByParcelId(ctx, authed(token, &parcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{
			ParcelIds: []string{id},
		}))
		if err != nil {
			t.Fatal(err)
		}
		details := res.Msg.Parcels[id].GetParcelDetails()
		if details.GetFeatureId() != tu.ParcelFeatureID(n) || details.GetFormattedAddress() == "" {
			t.Fatalf("parcel %d = %v", n, details)
		}

		// A different value on every run, so the stack can be reused.
		want := 40 + float64(time.Now().UnixNano()%100000)/1000
		if math.Abs(details.GetFrontageFt()-want) < 1e-6 {
			want += 1
		}
		// Correct the row read, with its etag (docs/archive/parcel-writes/spec.md).
		corrected, err := parcels.CorrectParcel(ctx, authed(token, &parcelsv1.CorrectParcelRequest{
			ParcelId:   id,
			Fields:     &parcelsv1.ParcelFields{FrontageFt: &want},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"frontage_ft"}},
			Etag:       new(details.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("CorrectParcel: %v", err)
		}
		if got := corrected.Msg.GetParcel(); math.Abs(got.GetFrontageFt()-want) > 1e-6 || got.GetEtag() == details.GetEtag() {
			t.Errorf("CorrectParcel returned frontage %v and etag %q, want %v and a new etag", got.GetFrontageFt(), got.GetEtag(), want)
		}

		back, err := parcels.GetFrontageFtByParcelId(ctx, authed(token, &parcelsv1.GetFrontageFtByParcelIdRequest{
			ParcelIds: []string{id},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got := back.Msg.Values[id]; math.Abs(got-want) > 1e-6 {
			t.Errorf("frontage read back %v, want %v", got, want)
		}
	})

	t.Run("parcel writes", func(t *testing.T) {
		// docs/archive/parcel-writes/spec.md, acceptance criterion 13 (in part):
		// create a parcel with geometry; correct, change, move and remove a
		// boundary on each timeline; retire it; and void another. The parcel has no legacy_id, so the stack can be reused:
		// each run makes its own. Its shape is outside the fixture tile.
		const square = `{"type":"Polygon","coordinates":[[[-139.5,-39.5],[-139.4996,-39.5],[-139.4996,-39.4996],[-139.5,-39.4996],[-139.5,-39.5]]]}`
		const half = `{"type":"Polygon","coordinates":[[[-139.5,-39.5],[-139.4998,-39.5],[-139.4998,-39.4996],[-139.5,-39.4996],[-139.5,-39.5]]]}`
		from := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		created, err := parcels.CreateParcel(ctx, authed(token, &parcelsv1.CreateParcelRequest{
			Fields: &parcelsv1.ParcelFields{
				AddressId: new(tu.AddressID(1)),
				LandUseId: new(tu.FixtureID(tu.LandUsePrefix, 1)),
			},
			EffectiveFrom: timestamppb.New(from),
			Geometry:      &parcelsv1.ParcelGeometryFields{WebGeometry: new(square)},
		}))
		if err != nil {
			t.Fatalf("CreateParcel: %v", err)
		}
		id := created.Msg.GetParcel().GetParcelId()
		if created.Msg.GetGeometry().GetFeatureId() == 0 || created.Msg.GetParcel().GetLandAreaSqFt() <= 0 {
			t.Errorf("CreateParcel returned %v", created.Msg)
		}

		read := func() *parcelsv1.ParcelGeometry {
			t.Helper()
			res, err := parcels.GetParcelGeometriesByParcelId(ctx, authed(token, &parcelsv1.GetParcelGeometriesByParcelIdRequest{ParcelIds: []string{id}}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.GetGeometries()[id]
		}
		g := read()
		if g.GetFeatureId() != created.Msg.GetGeometry().GetFeatureId() || g.GetEtag() != created.Msg.GetGeometry().GetEtag() {
			t.Fatalf("read back %v, want %v", g, created.Msg.GetGeometry())
		}

		corrected, err := parcels.CorrectParcelGeometry(ctx, authed(token, &parcelsv1.CorrectParcelGeometryRequest{
			ParcelId:   id,
			Fields:     &parcelsv1.ParcelGeometryFields{WebGeometry: new(half)},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"web_geometry"}},
			Etag:       new(g.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("CorrectParcelGeometry: %v", err)
		}
		if back := read(); back.GetEtag() != corrected.Msg.GetGeometry().GetEtag() || back.GetFeatureId() != g.GetFeatureId() ||
			!strings.Contains(back.GetWebGeometry(), "-139.4998") {
			t.Errorf("read back %v after the correction", back)
		}

		// The old etag is stale now.
		_, err = parcels.CorrectParcelGeometry(ctx, authed(token, &parcelsv1.CorrectParcelGeometryRequest{
			ParcelId:   id,
			Fields:     &parcelsv1.ParcelGeometryFields{WebGeometry: new(square)},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"web_geometry"}},
			Etag:       new(g.GetEtag()),
		}))
		if code := connect.CodeOf(err); code != connect.CodeAborted {
			t.Errorf("stale etag: got %v (%v), want Aborted", code, err)
		}

		// Change its attributes and its shape in 2024, then retire it in 2026.
		y2024, y2026 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		changed, err := parcels.ChangeParcel(ctx, authed(token, &parcelsv1.ChangeParcelRequest{
			ParcelId:      id,
			Fields:        &parcelsv1.ParcelFields{FrontageFt: new(55.0)},
			UpdateMask:    &fieldmaskpb.FieldMask{Paths: []string{"frontage_ft"}},
			EffectiveFrom: timestamppb.New(y2024),
			Etag:          new(created.Msg.GetParcel().GetEtag()),
		}))
		if err != nil {
			t.Fatalf("ChangeParcel: %v", err)
		}
		if p := changed.Msg.GetParcel(); p.GetFrontageFt() != 55 || !p.GetLegalValidFrom().AsTime().Equal(y2024) {
			t.Errorf("ChangeParcel returned %v", p)
		}
		reshaped, err := parcels.ChangeParcelGeometry(ctx, authed(token, &parcelsv1.ChangeParcelGeometryRequest{
			ParcelId:      id,
			Fields:        &parcelsv1.ParcelGeometryFields{WebGeometry: new(square)},
			UpdateMask:    &fieldmaskpb.FieldMask{Paths: []string{"web_geometry"}},
			EffectiveFrom: timestamppb.New(y2024),
		}))
		if err != nil {
			t.Fatalf("ChangeParcelGeometry: %v", err)
		}
		if reshaped.Msg.GetGeometry().GetFeatureId() != g.GetFeatureId() {
			t.Errorf("the changed shape has feature %d, want %d", reshaped.Msg.GetGeometry().GetFeatureId(), g.GetFeatureId())
		}
		// Boundary corrections on each timeline: the 2024 change was really in
		// 2023, and then it never happened at all.
		y2023 := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
		readAt := func(at time.Time) *parcelsv1.ParcelDetails {
			t.Helper()
			res, err := parcels.GetParcelsWithImprovementSummaryByParcelId(ctx, authed(token, &parcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{
				ParcelIds: []string{id},
				LegalAsOf: timestamppb.New(at),
			}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.Parcels[id].GetParcelDetails()
		}
		moved, err := parcels.MoveParcelBoundary(ctx, authed(token, &parcelsv1.MoveParcelBoundaryRequest{
			ParcelId: id,
			Boundary: timestamppb.New(y2024),
			MoveTo:   timestamppb.New(y2023),
			Etag:     new(changed.Msg.GetParcel().GetEtag()),
		}))
		if err != nil {
			t.Fatalf("MoveParcelBoundary: %v", err)
		}
		if len(moved.Msg.GetParcels()) != 2 {
			t.Errorf("MoveParcelBoundary returned %v", moved.Msg.GetParcels())
		}
		if got := readAt(y2023.AddDate(0, 6, 0)); got.GetFrontageFt() != 55 || !got.GetLegalValidFrom().AsTime().Equal(y2023) {
			t.Errorf("read in mid-2023 after the move: %v", got)
		}
		removed, err := parcels.RemoveParcelBoundary(ctx, authed(token, &parcelsv1.RemoveParcelBoundaryRequest{
			ParcelId: id,
			Boundary: timestamppb.New(y2023),
			Keep:     parcelsv1.Keep_KEEP_EARLIER,
			Etag:     new(moved.Msg.GetParcels()[0].GetEtag()),
		}))
		if err != nil {
			t.Fatalf("RemoveParcelBoundary: %v", err)
		}
		if got := readAt(y2024); got.GetFrontageFt() == 55 || !got.GetLegalValidFrom().AsTime().Equal(from) {
			t.Errorf("read in 2024 after the remove: %v", got)
		}
		geomMoved, err := parcels.MoveParcelGeometryBoundary(ctx, authed(token, &parcelsv1.MoveParcelGeometryBoundaryRequest{
			ParcelId: id,
			Boundary: timestamppb.New(y2024),
			MoveTo:   timestamppb.New(y2023),
			Etag:     new(reshaped.Msg.GetGeometry().GetEtag()),
		}))
		if err != nil {
			t.Fatalf("MoveParcelGeometryBoundary: %v", err)
		}
		if gs := geomMoved.Msg.GetGeometries(); len(gs) != 2 || !gs[1].GetLegalValidFrom().AsTime().Equal(y2023) {
			t.Errorf("MoveParcelGeometryBoundary returned %v", gs)
		}
		if _, err := parcels.RemoveParcelGeometryBoundary(ctx, authed(token, &parcelsv1.RemoveParcelGeometryBoundaryRequest{
			ParcelId: id,
			Boundary: timestamppb.New(y2023),
			Keep:     parcelsv1.Keep_KEEP_LATER,
		})); err != nil {
			t.Fatalf("RemoveParcelGeometryBoundary: %v", err)
		}
		if back := read(); !back.GetLegalValidFrom().AsTime().Equal(from) || back.GetFeatureId() != g.GetFeatureId() {
			t.Errorf("shape read back after the remove: %v", back)
		}

		retired, err := parcels.RetireParcel(ctx, authed(token, &parcelsv1.RetireParcelRequest{
			ParcelId:    id,
			EffectiveTo: timestamppb.New(y2026),
			Etag:        new(removed.Msg.GetParcel().GetEtag()),
		}))
		if err != nil {
			t.Fatalf("RetireParcel: %v", err)
		}
		if !retired.Msg.GetParcel().GetLegalValidTo().AsTime().Equal(y2026) {
			t.Errorf("RetireParcel returned %v", retired.Msg.GetParcel())
		}
		if back := read(); back != nil {
			t.Errorf("a retired parcel's shape is read now: %v", back)
		}
		// Read in 2025, before the retirement.
		before, err := parcels.GetParcelGeometriesByParcelId(ctx, authed(token, &parcelsv1.GetParcelGeometriesByParcelIdRequest{
			ParcelIds: []string{id},
			LegalAsOf: timestamppb.New(y2026.AddDate(-1, 0, 0)),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if gb := before.Msg.GetGeometries()[id]; gb == nil || !gb.GetLegalValidTo().AsTime().Equal(y2026) {
			t.Errorf("the shape in 2025 = %v, want one ending in 2026", gb)
		}

		// Void another parcel, created to be voided.
		other, err := parcels.CreateParcel(ctx, authed(token, &parcelsv1.CreateParcelRequest{
			Fields: &parcelsv1.ParcelFields{
				AddressId: new(tu.AddressID(1)),
				LandUseId: new(tu.FixtureID(tu.LandUsePrefix, 1)),
			},
			EffectiveFrom: timestamppb.New(from),
		}))
		if err != nil {
			t.Fatalf("CreateParcel: %v", err)
		}
		otherID := other.Msg.GetParcel().GetParcelId()
		if _, err := parcels.VoidParcel(ctx, authed(token, &parcelsv1.VoidParcelRequest{ParcelId: otherID})); err != nil {
			t.Fatalf("VoidParcel: %v", err)
		}
		gone, err := parcels.GetParcelsWithImprovementSummaryByParcelId(ctx, authed(token, &parcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{
			ParcelIds: []string{otherID},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := gone.Msg.GetParcels()[otherID]; ok {
			t.Error("a voided parcel is still read")
		}
		_, err = parcels.VoidParcel(ctx, authed(token, &parcelsv1.VoidParcelRequest{ParcelId: otherID}))
		if code := connect.CodeOf(err); code != connect.CodeNotFound {
			t.Errorf("voiding twice: got %v (%v), want NotFound", code, err)
		}
	})

	t.Run("address writes", func(t *testing.T) {
		// docs/archive/address-writes/spec.md, acceptance criterion 11: create,
		// correct, change, move a boundary, remove it, retire and void. The
		// address has no legacy_id, so the stack can be reused: each run makes
		// its own, and voids it at the end.
		addresses := addressesv1connect.NewAddressesServiceClient(httpClient, gatewayURL)
		from := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
		read := func(id string) *addressesv1.Address {
			t.Helper()
			res, err := addresses.GetAddressesById(ctx, authed(token, &addressesv1.GetAddressesByIdRequest{AddressIds: []string{id}}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.Addresses[id]
		}

		created, err := addresses.CreateAddress(ctx, authed(token, &addressesv1.CreateAddressRequest{
			Fields: &addressesv1.AddressFields{
				AddressLine_1: proto.String("99 Smoke Test Way"),
				Locality:      proto.String("Testville"),
				PostalCode:    proto.String("ZZ000"),
			},
			EffectiveFrom: timestamppb.New(from),
		}))
		if err != nil {
			t.Fatalf("CreateAddress: %v", err)
		}
		id := created.Msg.GetAddress().GetAddressId()
		a := read(id)
		if a.GetFormattedAddress() != "99 Smoke Test Way, Testville ZZ000" || !a.GetLegalValidFrom().AsTime().Equal(from) ||
			a.LegalValidTo != nil || a.GetEtag() != created.Msg.GetAddress().GetEtag() {
			t.Fatalf("created address reads back as %v", a)
		}

		corrected, err := addresses.CorrectAddress(ctx, authed(token, &addressesv1.CorrectAddressRequest{
			AddressId:  id,
			Fields:     &addressesv1.AddressFields{AddressLine_1: proto.String("98 Smoke Test Way")},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"address_line_1"}},
			Etag:       proto.String(a.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("CorrectAddress: %v", err)
		}
		a = read(id)
		if a.GetFormattedAddress() != "98 Smoke Test Way, Testville ZZ000" || a.GetEtag() != corrected.Msg.GetAddress().GetEtag() {
			t.Errorf("corrected address reads back as %v", a)
		}

		// The etag read before the correction is now stale.
		_, err = addresses.CorrectAddress(ctx, authed(token, &addressesv1.CorrectAddressRequest{
			AddressId:  id,
			Fields:     &addressesv1.AddressFields{PostalCode: proto.String("ZZ001")},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"postal_code"}},
			Etag:       proto.String(created.Msg.GetAddress().GetEtag()),
		}))
		if code := connect.CodeOf(err); code != connect.CodeAborted {
			t.Errorf("stale etag: got %v (%v), want Aborted", code, err)
		}

		// Change it in 2024, with the etag of the row containing 2024.
		change := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		changed, err := addresses.ChangeAddress(ctx, authed(token, &addressesv1.ChangeAddressRequest{
			AddressId:     id,
			Fields:        &addressesv1.AddressFields{PostalCode: proto.String("ZZ002")},
			UpdateMask:    &fieldmaskpb.FieldMask{Paths: []string{"postal_code"}},
			EffectiveFrom: timestamppb.New(change),
			Etag:          proto.String(a.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("ChangeAddress: %v", err)
		}
		a = read(id)
		if a.GetPostalCode() != "ZZ002" || !a.GetLegalValidFrom().AsTime().Equal(change) || a.GetEtag() != changed.Msg.GetAddress().GetEtag() {
			t.Errorf("changed address reads back as %v", a)
		}

		// The change was really in 2023: move the boundary, with the later row's etag.
		moved, err := addresses.MoveAddressBoundary(ctx, authed(token, &addressesv1.MoveAddressBoundaryRequest{
			AddressId: id, Boundary: timestamppb.New(change), MoveTo: timestamppb.New(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)),
			Etag: proto.String(a.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("MoveAddressBoundary: %v", err)
		}
		if n := len(moved.Msg.GetAddresses()); n != 2 {
			t.Fatalf("MoveAddressBoundary returned %d rows, want 2", n)
		}
		a = read(id)
		if a.GetLegalValidFrom().AsTime().Year() != 2023 || a.GetEtag() != moved.Msg.GetAddresses()[1].GetEtag() {
			t.Errorf("after the move, the address reads back as %v", a)
		}

		// It never changed at all: remove the boundary, keeping the later values.
		removed, err := addresses.RemoveAddressBoundary(ctx, authed(token, &addressesv1.RemoveAddressBoundaryRequest{
			AddressId: id, Boundary: a.GetLegalValidFrom(), Keep: addressesv1.Keep_KEEP_LATER, Etag: proto.String(a.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("RemoveAddressBoundary: %v", err)
		}
		a = read(id)
		if !a.GetLegalValidFrom().AsTime().Equal(from) || a.GetPostalCode() != "ZZ002" || a.GetEtag() != removed.Msg.GetAddress().GetEtag() {
			t.Errorf("after the remove, the address reads back as %v", a)
		}

		// Retire it in 2025. Afterwards, reads now leave it out.
		retire := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		if _, err := addresses.RetireAddress(ctx, authed(token, &addressesv1.RetireAddressRequest{
			AddressId: id, EffectiveTo: timestamppb.New(retire), Etag: proto.String(a.GetEtag()),
		})); err != nil {
			t.Fatalf("RetireAddress: %v", err)
		}
		if got := read(id); got != nil {
			t.Errorf("a retired address reads back now as %v", got)
		}

		// Void it, so repeated runs don't leave addresses behind.
		if _, err := addresses.VoidAddress(ctx, authed(token, &addressesv1.VoidAddressRequest{AddressId: id})); err != nil {
			t.Fatalf("VoidAddress: %v", err)
		}
		_, err = addresses.VoidAddress(ctx, authed(token, &addressesv1.VoidAddressRequest{AddressId: id}))
		if code := connect.CodeOf(err); code != connect.CodeNotFound {
			t.Errorf("void twice: got %v (%v), want NotFound", code, err)
		}
	})

	t.Run("bathrooms", func(t *testing.T) {
		// The half-bath parcel has 2 full and 1 half bath; parcel 17 has no
		// improvements. Each public response must also satisfy its own
		// protovalidate rules, which the gateway doesn't check on responses
		// (docs/archive/full-half-bathrooms/spec.md).
		half, none := tu.HalfBathParcel, 17
		ids := []string{tu.ParcelID(half), tu.ParcelID(none)}
		features := []int64{tu.ParcelFeatureID(half), tu.ParcelFeatureID(none)}

		sum, err := parcels.GetParcelsWithImprovementSummaryByParcelId(ctx, authed(token, &parcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{ParcelIds: ids}))
		if err != nil {
			t.Fatal(err)
		}
		byParcel, err := parcels.GetBathroomsByParcelId(ctx, authed(token, &parcelsv1.GetBathroomsByParcelIdRequest{ParcelIds: ids}))
		if err != nil {
			t.Fatal(err)
		}
		byFeature, err := parcels.GetBathroomsByFeatureId(ctx, authed(token, &parcelsv1.GetBathroomsByFeatureIdRequest{FeatureIds: features}))
		if err != nil {
			t.Fatal(err)
		}
		for name, msg := range map[string]proto.Message{"summary": sum.Msg, "by parcel": byParcel.Msg, "by feature": byFeature.Msg} {
			if err := protovalidate.Validate(msg); err != nil {
				t.Errorf("%s response breaks its rules: %v", name, err)
			}
		}

		if s := sum.Msg.Parcels[tu.ParcelID(half)].GetImprovementSummary(); s.GetTotalFullBathrooms() != 2 || s.GetTotalHalfBathrooms() != 1 || s.GetTotalBathrooms() != 2.5 {
			t.Errorf("parcel %d summary bathrooms = %d full, %d half, %v total; want 2, 1, 2.5",
				half, s.GetTotalFullBathrooms(), s.GetTotalHalfBathrooms(), s.GetTotalBathrooms())
		}
		if s := sum.Msg.Parcels[tu.ParcelID(none)].GetImprovementSummary(); s.GetTotalFullBathrooms() != 0 || s.GetTotalHalfBathrooms() != 0 || s.GetTotalBathrooms() != 0 {
			t.Errorf("unimproved parcel %d summary bathrooms = %v, want all 0", none, s)
		}
		if got := byParcel.Msg.Values[tu.ParcelID(half)]; got != 2.5 {
			t.Errorf("GetBathroomsByParcelId[%d] = %v, want 2.5", half, got)
		}
		if got := byFeature.Msg.Values[tu.ParcelFeatureID(half)]; got != 2.5 {
			t.Errorf("GetBathroomsByFeatureId[%d] = %v, want 2.5", half, got)
		}
	})

	t.Run("correcting an unknown parcel is NotFound", func(t *testing.T) {
		v := 10.0
		_, err := parcels.CorrectParcel(ctx, authed(token, &parcelsv1.CorrectParcelRequest{
			ParcelId:   tu.MissingID,
			Fields:     &parcelsv1.ParcelFields{FrontageFt: &v},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"frontage_ft"}},
		}))
		if code := connect.CodeOf(err); code != connect.CodeNotFound {
			t.Errorf("got %v (%v), want NotFound", code, err)
		}
	})

	t.Run("tile", func(t *testing.T) {
		tile := tu.FixtureTile
		req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/tiles/get_parcel_tiles/%d/%d/%d", gatewayURL, tile.Z, tile.X, tile.Y), nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || len(body) == 0 {
			t.Errorf("tile: status %d, %d bytes; want 200 and a non-empty MVT", res.StatusCode, len(body))
		}
		if ct := res.Header.Get("Content-Type"); !strings.Contains(ct, "protobuf") {
			t.Errorf("tile Content-Type %q", ct)
		}
	})

	t.Run("tile JSON", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, gatewayURL+"/tiles/get_parcel_tiles", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var tj struct {
			Tiles []string `json:"tiles"`
		}
		if err := json.NewDecoder(res.Body).Decode(&tj); err != nil || res.StatusCode != http.StatusOK || len(tj.Tiles) == 0 {
			t.Errorf("TileJSON: status %d, tiles %v, err %v", res.StatusCode, tj.Tiles, err)
		}
	})

	t.Run("real property transfers", func(t *testing.T) {
		transfers := transfersv1connect.NewRealPropertyTransfersServiceClient(httpClient, gatewayURL)
		res, err := transfers.GetTransfersByParcelId(ctx, authed(token, &transfersv1.GetTransfersByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(tu.MultiOwnerParcel)},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Msg.Transfers) != 1 || res.Msg.Transfers[0].GetTransferId() != tu.TransferID(tu.MultiGranteeTransfer) {
			t.Fatalf("parcel %d transfers = %v", tu.MultiOwnerParcel, res.Msg.Transfers)
		}
		tr := res.Msg.Transfers[0]
		if len(tr.GetParcels()) != 1 || len(tr.GetParcels()[0].GetGrantees()) != 2 || len(tr.GetParties()) != 3 {
			t.Errorf("transfer %d = %v, want 2 grantee shares and 3 parties", tu.MultiGranteeTransfer, tr)
		}
		if pi := res.Msg.GetPageInfo(); pi.GetHasNextPage() || pi.GetEndCursor() == "" || pi.GetEndCursor() != pi.GetStartCursor() {
			t.Errorf("page info = %v", pi)
		}

		tooBig := int32(101)
		_, err = transfers.GetTransfersByParcelId(ctx, authed(token, &transfersv1.GetTransfersByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(1)}, First: &tooBig,
		}))
		if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
			t.Errorf("first = 101: got %v (%v), want InvalidArgument", code, err)
		}
	})

	t.Run("countries and administrative areas", func(t *testing.T) {
		addresses := addressesv1connect.NewAddressesServiceClient(httpClient, gatewayURL)
		zz, zzFX := tu.FixtureID(tu.CountryPrefix, 1), tu.FixtureID(tu.AdministrativeAreaPrefix, 1)

		cr, err := addresses.GetCountries(ctx, authed(token, &addressesv1.GetCountriesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if c := cr.Msg.GetCountries()[zz]; c.GetCode() != "ZZ" {
			t.Fatalf("countries[ZZ] = %v", c)
		}

		ar, err := addresses.GetAdministrativeAreas(ctx, authed(token, &addressesv1.GetAdministrativeAreasRequest{CountryId: zz}))
		if err != nil {
			t.Fatal(err)
		}
		if a := ar.Msg.GetAdministrativeAreas()[zzFX]; a.GetCode() != "ZZ-FX" || a.GetCountryId() != zz {
			t.Fatalf("ZZ's areas = %v", ar.Msg.GetAdministrativeAreas())
		}

		nr, err := addresses.GetCountriesByName(ctx, authed(token, &addressesv1.GetCountriesByNameRequest{Names: []string{"Testland"}}))
		if err != nil {
			t.Fatal(err)
		}
		if c := nr.Msg.GetCountries()["Testland"]; c.GetId() != zz {
			t.Fatalf("countries by name = %v", nr.Msg.GetCountries())
		}
	})

	t.Run("country writes", func(t *testing.T) {
		// docs/archive/country-writes/spec.md, acceptance criterion 11: create a
		// country, add and remove a name, rename it, find it by both names,
		// and delete it. A run that failed part way may have left ZQ behind,
		// so it's deleted first.
		addresses := addressesv1connect.NewAddressesServiceClient(httpClient, gatewayURL)
		const code = "ZQ"
		countries := func() map[string]*addressesv1.Country {
			t.Helper()
			res, err := addresses.GetCountries(ctx, authed(token, &addressesv1.GetCountriesRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.GetCountries()
		}
		for id, c := range countries() {
			if c.GetCode() == code {
				if _, err := addresses.DeleteCountry(ctx, authed(token, &addressesv1.DeleteCountryRequest{CountryId: id})); err != nil {
					t.Fatalf("delete a leftover %s: %v", code, err)
				}
			}
		}

		created, err := addresses.CreateCountry(ctx, authed(token, &addressesv1.CreateCountryRequest{
			Fields: &addressesv1.CountryFields{Code: new(code), Name: new("Smokeland")},
		}))
		if err != nil {
			t.Fatal(err)
		}
		id := created.Msg.GetCountry().GetId()

		added, err := addresses.AddCountryName(ctx, authed(token, &addressesv1.AddCountryNameRequest{CountryId: id, Name: "Smokeland Republic"}))
		if err != nil {
			t.Fatal(err)
		}
		listed, err := addresses.GetCountryNames(ctx, authed(token, &addressesv1.GetCountryNamesRequest{CountryId: id}))
		if err != nil {
			t.Fatal(err)
		}
		if n := listed.Msg.GetNames(); len(n) != 2 || n[added.Msg.GetName().GetId()].GetOwn() {
			t.Fatalf("names after adding one = %v; want Smokeland and Smokeland Republic, not own", n)
		}
		if _, err := addresses.RemoveCountryName(ctx, authed(token, &addressesv1.RemoveCountryNameRequest{
			CountryNameId: added.Msg.GetName().GetId(),
		})); err != nil {
			t.Fatal(err)
		}

		renamed, err := addresses.CorrectCountry(ctx, authed(token, &addressesv1.CorrectCountryRequest{
			CountryId:  id,
			Fields:     &addressesv1.CountryFields{Name: new("New Smokeland")},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
			Etag:       new(created.Msg.GetCountry().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}
		found, err := addresses.GetCountriesByName(ctx, authed(token, &addressesv1.GetCountriesByNameRequest{
			Names: []string{"Smokeland", "new smokeland"},
		}))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Smokeland", "new smokeland"} {
			if c := found.Msg.GetCountries()[name]; c.GetId() != id || c.GetName() != "New Smokeland" {
				t.Errorf("%q finds %v; want the renamed %s", name, c, code)
			}
		}

		if _, err := addresses.DeleteCountry(ctx, authed(token, &addressesv1.DeleteCountryRequest{
			CountryId: id, Etag: new(renamed.Msg.GetCountry().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		if _, ok := countries()[id]; ok {
			t.Errorf("%s is still listed after its delete", code)
		}
	})

	t.Run("land use writes", func(t *testing.T) {
		// docs/archive/land-use-writes/spec.md, acceptance criterion 13: create a type
		// and a land use under it, correct both, read them back, and delete
		// the land use and then the type. A run that failed part way may have
		// left them behind, so they're deleted first.
		landUses := landusesv1connect.NewLandUsesServiceClient(httpClient, gatewayURL)
		read := func() (map[string]*landusesv1.LandUse, map[string]*landusesv1.LandUseType) {
			t.Helper()
			lu, err := landUses.GetLandUses(ctx, authed(token, &landusesv1.GetLandUsesRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			lt, err := landUses.GetLandUseTypes(ctx, authed(token, &landusesv1.GetLandUseTypesRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			return lu.Msg.GetLandUses(), lt.Msg.GetLandUseTypes()
		}
		leftUses, leftTypes := read()
		for id, lu := range leftUses {
			if strings.HasPrefix(lu.GetName(), "Smoke ") {
				if _, err := landUses.DeleteLandUse(ctx, authed(token, &landusesv1.DeleteLandUseRequest{LandUseId: id})); err != nil {
					t.Fatalf("delete a leftover %q: %v", lu.GetName(), err)
				}
			}
		}
		for id, lt := range leftTypes {
			if strings.HasPrefix(lt.GetName(), "Smoke ") {
				if _, err := landUses.DeleteLandUseType(ctx, authed(token, &landusesv1.DeleteLandUseTypeRequest{LandUseTypeId: id})); err != nil {
					t.Fatalf("delete a leftover %q: %v", lt.GetName(), err)
				}
			}
		}

		ct, err := landUses.CreateLandUseType(ctx, authed(token, &landusesv1.CreateLandUseTypeRequest{
			Fields: &landusesv1.LandUseTypeFields{Name: new("Smoke type")},
		}))
		if err != nil {
			t.Fatal(err)
		}
		typeID := ct.Msg.GetLandUseType().GetId()
		cu, err := landUses.CreateLandUse(ctx, authed(token, &landusesv1.CreateLandUseRequest{
			Fields: &landusesv1.LandUseFields{Name: new("  Smoke use "), Code: new("SMK"), LandUseTypeId: new(typeID)},
		}))
		if err != nil {
			t.Fatal(err)
		}
		useID := cu.Msg.GetLandUse().GetId()
		if lu := cu.Msg.GetLandUse(); lu.GetName() != "Smoke use" || lu.GetLandUseTypeName() != "Smoke type" {
			t.Errorf("created %v; want Smoke use, trimmed, of Smoke type", lu)
		}

		rt, err := landUses.CorrectLandUseType(ctx, authed(token, &landusesv1.CorrectLandUseTypeRequest{
			LandUseTypeId: typeID,
			Fields:        &landusesv1.LandUseTypeFields{Name: new("Smoke type, renamed")},
			UpdateMask:    &fieldmaskpb.FieldMask{Paths: []string{"name"}},
			Etag:          new(ct.Msg.GetLandUseType().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}
		ru, err := landUses.CorrectLandUse(ctx, authed(token, &landusesv1.CorrectLandUseRequest{
			LandUseId:  useID,
			Fields:     &landusesv1.LandUseFields{Description: new("Corrected by the smoke test")},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"description", "code"}},
			Etag:       new(cu.Msg.GetLandUse().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}

		uses, types := read()
		if lu := uses[useID]; lu.GetDescription() != "Corrected by the smoke test" || lu.GetCode() != "" ||
			lu.GetLandUseTypeName() != "Smoke type, renamed" || lu.GetEtag() != ru.Msg.GetLandUse().GetEtag() {
			t.Errorf("read back %v; want the corrected land use, code cleared, of the renamed type", lu)
		}
		if lt := types[typeID]; lt.GetName() != "Smoke type, renamed" || lt.GetEtag() != rt.Msg.GetLandUseType().GetEtag() {
			t.Errorf("read back type %v; want the renamed type", lt)
		}

		_, err = landUses.DeleteLandUseType(ctx, authed(token, &landusesv1.DeleteLandUseTypeRequest{LandUseTypeId: typeID}))
		if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("delete the type while a land use has it: %v; want FailedPrecondition", err)
		}
		if _, err := landUses.DeleteLandUse(ctx, authed(token, &landusesv1.DeleteLandUseRequest{
			LandUseId: useID, Etag: new(ru.Msg.GetLandUse().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		if _, err := landUses.DeleteLandUseType(ctx, authed(token, &landusesv1.DeleteLandUseTypeRequest{
			LandUseTypeId: typeID, Etag: new(rt.Msg.GetLandUseType().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		uses, types = read()
		if _, ok := uses[useID]; ok {
			t.Error("the land use is still listed after its delete")
		}
		if _, ok := types[typeID]; ok {
			t.Error("the type is still listed after its delete")
		}
	})

	t.Run("improvement type writes", func(t *testing.T) {
		// docs/archive/improvement-type-writes/spec.md, acceptance criterion 11:
		// create an improvement type, correct it, read it back, and delete
		// it. A run that failed part way may have left it behind, so it's
		// deleted first.
		improvements := improvementsv1connect.NewImprovementsServiceClient(httpClient, gatewayURL)
		read := func() map[string]*improvementsv1.ImprovementType {
			t.Helper()
			res, err := improvements.GetImprovementTypes(ctx, authed(token, &improvementsv1.GetImprovementTypesRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.GetImprovementTypes()
		}
		for id, it := range read() {
			if strings.HasPrefix(it.GetName(), "Smoke ") {
				if _, err := improvements.DeleteImprovementType(ctx, authed(token, &improvementsv1.DeleteImprovementTypeRequest{ImprovementTypeId: id})); err != nil {
					t.Fatalf("delete a leftover %q: %v", it.GetName(), err)
				}
			}
		}

		created, err := improvements.CreateImprovementType(ctx, authed(token, &improvementsv1.CreateImprovementTypeRequest{
			Fields: &improvementsv1.ImprovementTypeFields{Name: new("  Smoke shed "), Code: new("SMK")},
		}))
		if err != nil {
			t.Fatal(err)
		}
		id := created.Msg.GetImprovementType().GetId()
		if it := created.Msg.GetImprovementType(); it.GetName() != "Smoke shed" || it.GetCode() != "SMK" {
			t.Errorf("created %v; want Smoke shed, trimmed, code SMK", it)
		}

		corrected, err := improvements.CorrectImprovementType(ctx, authed(token, &improvementsv1.CorrectImprovementTypeRequest{
			ImprovementTypeId: id,
			Fields:            &improvementsv1.ImprovementTypeFields{Name: new("Smoke outbuilding")},
			UpdateMask:        &fieldmaskpb.FieldMask{Paths: []string{"name", "code"}},
			Etag:              new(created.Msg.GetImprovementType().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if it := read()[id]; it.GetName() != "Smoke outbuilding" || it.GetCode() != "" ||
			it.GetEtag() != corrected.Msg.GetImprovementType().GetEtag() {
			t.Errorf("read back %v; want the renamed type, code cleared", it)
		}

		if _, err := improvements.DeleteImprovementType(ctx, authed(token, &improvementsv1.DeleteImprovementTypeRequest{
			ImprovementTypeId: id, Etag: new(corrected.Msg.GetImprovementType().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		if _, ok := read()[id]; ok {
			t.Error("the type is still listed after its delete")
		}
	})

	t.Run("affordance type writes", func(t *testing.T) {
		// docs/archive/affordance-type-writes/spec.md, acceptance criterion 16: list
		// the affordance types, create one, correct it, read it back, and
		// delete it. A run that failed part way may have left it behind, so
		// it's deleted first.
		affordances := affordancesv1connect.NewAffordancesServiceClient(httpClient, gatewayURL)
		read := func() map[string]*affordancesv1.AffordanceType {
			t.Helper()
			res, err := affordances.GetAffordanceTypes(ctx, authed(token, &affordancesv1.GetAffordanceTypesRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.GetAffordanceTypes()
		}
		types := read()
		if base := types[tu.FixtureID(tu.AffordanceTypePrefix, 1)]; base.GetName() != "Base zoning" || !base.GetRequiresZoning() {
			t.Errorf("fixture Base zoning read as %v; want it requiring a zoning", base)
		}
		for id, at := range types {
			if strings.HasPrefix(at.GetName(), "Smoke ") {
				if _, err := affordances.DeleteAffordanceType(ctx, authed(token, &affordancesv1.DeleteAffordanceTypeRequest{AffordanceTypeId: id})); err != nil {
					t.Fatalf("delete a leftover %q: %v", at.GetName(), err)
				}
			}
		}

		created, err := affordances.CreateAffordanceType(ctx, authed(token, &affordancesv1.CreateAffordanceTypeRequest{
			Fields: &affordancesv1.AffordanceTypeFields{Name: new("  Smoke overlay "), Code: new("SMK")},
		}))
		if err != nil {
			t.Fatal(err)
		}
		id := created.Msg.GetAffordanceType().GetId()
		if at := created.Msg.GetAffordanceType(); at.GetName() != "Smoke overlay" || at.GetCode() != "SMK" || at.GetRequiresZoning() {
			t.Errorf("created %v; want Smoke overlay, trimmed, code SMK, not requiring a zoning", at)
		}

		corrected, err := affordances.CorrectAffordanceType(ctx, authed(token, &affordancesv1.CorrectAffordanceTypeRequest{
			AffordanceTypeId: id,
			Fields:           &affordancesv1.AffordanceTypeFields{Name: new("Smoke base zoning"), RequiresZoning: new(true)},
			UpdateMask:       &fieldmaskpb.FieldMask{Paths: []string{"name", "code", "requires_zoning"}},
			Etag:             new(created.Msg.GetAffordanceType().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if at := read()[id]; at.GetName() != "Smoke base zoning" || at.GetCode() != "" || !at.GetRequiresZoning() ||
			at.GetEtag() != corrected.Msg.GetAffordanceType().GetEtag() {
			t.Errorf("read back %v; want the renamed type, code cleared, requiring a zoning", at)
		}

		if _, err := affordances.DeleteAffordanceType(ctx, authed(token, &affordancesv1.DeleteAffordanceTypeRequest{
			AffordanceTypeId: id, Etag: new(corrected.Msg.GetAffordanceType().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		if _, ok := read()[id]; ok {
			t.Error("the type is still listed after its delete")
		}
	})

	t.Run("administrative area writes", func(t *testing.T) {
		// docs/archive/administrative-area-writes/spec.md, acceptance criterion 13:
		// create an area in ZZ, rename and recode it, see it in
		// GetAdministrativeAreas, and delete it. A run that failed part way may
		// have left ZZ-SQ or ZZ-SR behind, so they're deleted first.
		addresses := addressesv1connect.NewAddressesServiceClient(httpClient, gatewayURL)
		zz := tu.FixtureID(tu.CountryPrefix, 1)
		const code, recode = "ZZ-SQ", "ZZ-SR"
		areas := func() map[string]*addressesv1.AdministrativeArea {
			t.Helper()
			res, err := addresses.GetAdministrativeAreas(ctx, authed(token, &addressesv1.GetAdministrativeAreasRequest{CountryId: zz}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.GetAdministrativeAreas()
		}
		for id, a := range areas() {
			if a.GetCode() == code || a.GetCode() == recode {
				if _, err := addresses.DeleteAdministrativeArea(ctx, authed(token, &addressesv1.DeleteAdministrativeAreaRequest{AdministrativeAreaId: id})); err != nil {
					t.Fatalf("delete a leftover %s: %v", a.GetCode(), err)
				}
			}
		}

		created, err := addresses.CreateAdministrativeArea(ctx, authed(token, &addressesv1.CreateAdministrativeAreaRequest{
			Fields: &addressesv1.AdministrativeAreaFields{Code: new(code), Name: new("Smoke Province"), CountryId: new(zz)},
		}))
		if err != nil {
			t.Fatal(err)
		}
		id := created.Msg.GetAdministrativeArea().GetId()

		corrected, err := addresses.CorrectAdministrativeArea(ctx, authed(token, &addressesv1.CorrectAdministrativeAreaRequest{
			AdministrativeAreaId: id,
			Fields:               &addressesv1.AdministrativeAreaFields{Code: new(recode), Name: new("Smoke Region")},
			UpdateMask:           &fieldmaskpb.FieldMask{Paths: []string{"code", "name"}},
			Etag:                 new(created.Msg.GetAdministrativeArea().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}
		listed := areas()[id]
		if listed.GetCode() != recode || listed.GetName() != "Smoke Region" || listed.GetEtag() != corrected.Msg.GetAdministrativeArea().GetEtag() {
			t.Errorf("listed %v; want %s Smoke Region with the correction's etag", listed, recode)
		}

		if _, err := addresses.DeleteAdministrativeArea(ctx, authed(token, &addressesv1.DeleteAdministrativeAreaRequest{
			AdministrativeAreaId: id, Etag: new(corrected.Msg.GetAdministrativeArea().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		if _, ok := areas()[id]; ok {
			t.Errorf("%s is still listed after its delete", recode)
		}
	})

	t.Run("addresses and parties", func(t *testing.T) {
		// Parcel 3 -> its owner, party 3 -> the owner's parcels and mailing address.
		parties := partiesv1connect.NewPartiesServiceClient(httpClient, gatewayURL)
		parcels := parcelsv1connect.NewParcelsServiceClient(httpClient, gatewayURL)
		pr, err := parties.GetPartiesById(ctx, authed(token, &partiesv1.GetPartiesByIdRequest{
			PartyIds: []string{tu.PartyID(3)},
		}))
		if err != nil {
			t.Fatal(err)
		}
		owner := pr.Msg.GetParties()[tu.PartyID(3)]
		if owner.GetName() != "Fixture Owner 3" || owner.GetMailingAddressId() != tu.AddressID(3) {
			t.Fatalf("party 3 = %v", owner)
		}

		one := int32(1)
		pp, err := parcels.GetParcelsByPartyId(ctx, authed(token, &parcelsv1.GetParcelsByPartyIdRequest{
			PartyId: tu.PartyID(3), First: &one,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(pp.Msg.Parcels) != 1 || !pp.Msg.GetPageInfo().GetHasNextPage() {
			t.Fatalf("party 3 parcels, first page = %v", pp.Msg)
		}
		next, err := parcels.GetParcelsByPartyId(ctx, authed(token, &parcelsv1.GetParcelsByPartyIdRequest{
			PartyId: tu.PartyID(3), After: pp.Msg.GetPageInfo().EndCursor,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(next.Msg.Parcels) != 2 || next.Msg.GetPageInfo().GetHasNextPage() {
			t.Errorf("party 3 parcels after the first = %v, want the other 2", next.Msg)
		}

		addresses := addressesv1connect.NewAddressesServiceClient(httpClient, gatewayURL)
		ar, err := addresses.GetAddressesById(ctx, authed(token, &addressesv1.GetAddressesByIdRequest{
			AddressIds: []string{owner.GetMailingAddressId()},
		}))
		if err != nil {
			t.Fatal(err)
		}
		if a := ar.Msg.GetAddresses()[tu.AddressID(3)]; a.GetCountry().GetCode() != "ZZ" || a.GetCoordinates() == nil {
			t.Errorf("address 3 = %v", a)
		}
		ap, err := parcels.GetParcelsByAddressId(ctx, authed(token, &parcelsv1.GetParcelsByAddressIdRequest{
			AddressId: tu.AddressID(3),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(ap.Msg.Parcels) != 1 || ap.Msg.Parcels[0].GetParcelId() != tu.ParcelID(3) {
			t.Errorf("parcels at address 3 = %v", ap.Msg)
		}

		_, err = parcels.GetParcelsByPartyId(ctx, authed(token, &parcelsv1.GetParcelsByPartyIdRequest{PartyId: "not-a-uuid"}))
		if code := connect.CodeOf(err); code != connect.CodeInvalidArgument {
			t.Errorf("non-UUID party: got %v (%v), want InvalidArgument", code, err)
		}
	})

	t.Run("party writes", func(t *testing.T) {
		// Create a party at address 21, move its mailing address to address
		// 19 a year later, and read both versions back; then move that
		// boundary, retire the party and void it (docs/archive/party-writes/spec.md,
		// criterion 11).
		parties := partiesv1connect.NewPartiesServiceClient(httpClient, gatewayURL)
		read := func(id string, at time.Time) *partiesv1.Party {
			t.Helper()
			res, err := parties.GetPartiesById(ctx, authed(token, &partiesv1.GetPartiesByIdRequest{
				PartyIds: []string{id}, LegalAsOf: timestamppb.New(at),
			}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.GetParties()[id]
		}
		from := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
		change := time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC)

		created, err := parties.CreateParty(ctx, authed(token, &partiesv1.CreatePartyRequest{
			Fields: &partiesv1.PartyFields{
				Name:             proto.String(" Smoke Test Owner "),
				MailingAddressId: proto.String(tu.AddressID(21)),
			},
			EffectiveFrom: timestamppb.New(from),
		}))
		if err != nil {
			t.Fatalf("CreateParty: %v", err)
		}
		id := created.Msg.GetParty().GetPartyId()
		p := read(id, from)
		if p.GetName() != "Smoke Test Owner" || p.GetMailingAddressId() != tu.AddressID(21) ||
			!p.GetLegalValidFrom().AsTime().Equal(from) || p.LegalValidTo != nil || p.GetEtag() != created.Msg.GetParty().GetEtag() {
			t.Fatalf("created party reads back as %v", p)
		}

		changed, err := parties.ChangeParty(ctx, authed(token, &partiesv1.ChangePartyRequest{
			PartyId:       id,
			Fields:        &partiesv1.PartyFields{MailingAddressId: proto.String(tu.AddressID(19))},
			UpdateMask:    &fieldmaskpb.FieldMask{Paths: []string{"mailing_address_id"}},
			EffectiveFrom: timestamppb.New(change),
			Etag:          proto.String(p.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("ChangeParty: %v", err)
		}
		before, after := read(id, from), read(id, change)
		if before.GetMailingAddressId() != tu.AddressID(21) || !before.GetLegalValidTo().AsTime().Equal(change) {
			t.Errorf("before the change, the party reads back as %v", before)
		}
		if after.GetName() != "Smoke Test Owner" || after.GetMailingAddressId() != tu.AddressID(19) ||
			after.GetMailingAddress() != "19 Fixture Way, Testville ZZ000" || after.GetEtag() != changed.Msg.GetParty().GetEtag() {
			t.Errorf("after the change, the party reads back as %v", after)
		}

		// The etag read before the change is now stale.
		_, err = parties.CorrectParty(ctx, authed(token, &partiesv1.CorrectPartyRequest{
			PartyId:    id,
			Fields:     &partiesv1.PartyFields{Name: proto.String("Smoke Test Owner Corrected")},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}},
			LegalAsOf:  timestamppb.New(from),
			Etag:       proto.String(p.GetEtag()),
		}))
		if code := connect.CodeOf(err); code != connect.CodeAborted {
			t.Errorf("stale etag: got %v (%v), want Aborted", code, err)
		}

		// The change was really in 2023: move the boundary, with the later
		// row's etag.
		moveTo := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)
		moved, err := parties.MovePartyBoundary(ctx, authed(token, &partiesv1.MovePartyBoundaryRequest{
			PartyId: id, Boundary: timestamppb.New(change), MoveTo: timestamppb.New(moveTo),
			Etag: proto.String(after.GetEtag()),
		}))
		if err != nil {
			t.Fatalf("MovePartyBoundary: %v", err)
		}
		if n := len(moved.Msg.GetParties()); n != 2 {
			t.Fatalf("MovePartyBoundary returned %d rows, want 2", n)
		}
		if p := read(id, change); p.GetMailingAddressId() != tu.AddressID(21) || !p.GetLegalValidTo().AsTime().Equal(moveTo) {
			t.Errorf("after the move, the party reads back in 2022 as %v", p)
		}

		// Retire it in 2025; reads from then leave it out.
		retire := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		if _, err := parties.RetireParty(ctx, authed(token, &partiesv1.RetirePartyRequest{
			PartyId: id, EffectiveTo: timestamppb.New(retire), Etag: proto.String(moved.Msg.GetParties()[1].GetEtag()),
		})); err != nil {
			t.Fatalf("RetireParty: %v", err)
		}
		if p := read(id, retire); p != nil {
			t.Errorf("a retired party reads back in 2025 as %v", p)
		}
		if p := read(id, moveTo); p.GetMailingAddressId() != tu.AddressID(19) || !p.GetLegalValidTo().AsTime().Equal(retire) {
			t.Errorf("the retired party reads back in 2023 as %v", p)
		}

		// Void it, so repeated runs don't leave parties behind. Party 1
		// owns parcels, so voiding it is refused.
		if _, err := parties.VoidParty(ctx, authed(token, &partiesv1.VoidPartyRequest{PartyId: id})); err != nil {
			t.Fatalf("VoidParty: %v", err)
		}
		if p := read(id, moveTo); p != nil {
			t.Errorf("a voided party reads back as %v", p)
		}
		_, err = parties.VoidParty(ctx, authed(token, &partiesv1.VoidPartyRequest{PartyId: tu.PartyID(1)}))
		if code := connect.CodeOf(err); code != connect.CodeFailedPrecondition {
			t.Errorf("voiding an owner: got %v (%v), want FailedPrecondition", code, err)
		}
	})

	t.Run("parcel extents", func(t *testing.T) {
		parcels := parcelsv1connect.NewParcelsServiceClient(httpClient, gatewayURL)
		res, err := parcels.GetParcelExtentsWGS84ByParcelId(ctx, authed(token, &parcelsv1.GetParcelExtentsWGS84ByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(1)},
		}))
		if err != nil {
			t.Fatal(err)
		}
		// Parcel 1 is the 0.0004-degree square at (-140, -40).
		e := res.Msg.GetExtents()[tu.ParcelID(1)]
		if e == nil || e.GetMinX() != -140 || e.GetMinY() != -40 || e.GetMaxX() <= e.GetMinX() || e.GetMaxY() <= e.GetMinY() {
			t.Errorf("parcel 1 extent = %v", e)
		}
	})

	t.Run("transfers by party", func(t *testing.T) {
		transfers := transfersv1connect.NewRealPropertyTransfersServiceClient(httpClient, gatewayURL)
		res, err := transfers.GetTransfersByPartyId(ctx, authed(token, &transfersv1.GetTransfersByPartyIdRequest{
			PartyIds: []string{tu.PartyID(1)},
		}))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, tr := range res.Msg.Transfers {
			got = append(got, tr.GetTransferId())
		}
		if want := []string{tu.TransferID(5), tu.TransferID(2)}; !slices.Equal(got, want) {
			t.Errorf("party 1 transfers = %v, want %v", got, want)
		}
	})

	t.Run("improvement qualities", func(t *testing.T) {
		improvements := improvementsv1connect.NewImprovementsServiceClient(httpClient, gatewayURL)
		res, err := improvements.GetImprovementQualities(ctx, authed(token, &improvementsv1.GetImprovementQualitiesRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		q := res.Msg.GetImprovementQualities()
		if len(q) != 2 || q[tu.ImprovementQualityID(1)].GetName() != "Fixture Standard" {
			t.Errorf("improvement qualities = %v", q)
		}
	})

	t.Run("improvements by ID", func(t *testing.T) {
		// Improvement 1 and the secondary building on parcel 3, which has its
		// own owner. The response must satisfy its own protovalidate rules.
		improvements := improvementsv1connect.NewImprovementsServiceClient(httpClient, gatewayURL)
		val := tu.FixtureID(tu.ValuationPrefix, 1)
		res, err := improvements.GetImprovementsById(ctx, authed(token, &improvementsv1.GetImprovementsByIdRequest{
			ImprovementIds: []string{tu.ImprovementID(1), tu.ImprovementID(tu.SecondaryImprovement)},
			ValuationId:    &val,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if err := protovalidate.Validate(res.Msg); err != nil {
			t.Errorf("response breaks its rules: %v", err)
		}
		got := res.Msg.GetImprovements()
		if m := got[tu.ImprovementID(1)]; m.GetBathrooms() != 2.5 || m.GetMarketValue() != "82000.0000" ||
			len(m.GetParcels()) != 1 || m.GetParcels()[0].GetParcelId() != tu.ParcelID(1) {
			t.Errorf("improvement 1 = %v", m)
		}
		if m := got[tu.ImprovementID(tu.SecondaryImprovement)]; len(m.GetParties()) != 1 || m.GetParties()[0].GetPartyId() != tu.PartyID(5) {
			t.Errorf("improvement 16 = %v, want party 5 only", m)
		}
	})

	t.Run("values in an earlier valuation", func(t *testing.T) {
		// The parcel's building was demolished after the valuation, whose rows
		// have ended (docs/archive/valuation-read-rule/spec.md).
		parcels := parcelsv1connect.NewParcelsServiceClient(httpClient, gatewayURL)
		val, id := tu.FixtureID(tu.ValuationPrefix, tu.EarlierValuation), tu.ParcelID(tu.DemolishedParcel)
		res, err := parcels.GetParcelsWithImprovementSummaryByParcelId(ctx, authed(token, &parcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{
			ParcelIds: []string{id}, ValuationId: &val,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if err := protovalidate.Validate(res.Msg); err != nil {
			t.Errorf("response breaks its rules: %v", err)
		}
		d, s := res.Msg.GetParcels()[id].GetParcelDetails(), res.Msg.GetParcels()[id].GetImprovementSummary()
		if d.GetMarketLandValue() != "170000.0000" || s.GetTotalMarketImprovementValue() != "108000.0000" || len(s.GetImprovementIds()) != 0 {
			t.Errorf("parcel 16 in valuation 2: land %q, improvements %q, listed %v; want 170000.0000, 108000.0000 and none",
				d.GetMarketLandValue(), s.GetTotalMarketImprovementValue(), s.GetImprovementIds())
		}
	})

	t.Run("improvements by party", func(t *testing.T) {
		improvements := improvementsv1connect.NewImprovementsServiceClient(httpClient, gatewayURL)
		res, err := improvements.GetImprovementsByPartyId(ctx, authed(token, &improvementsv1.GetImprovementsByPartyIdRequest{
			PartyId: tu.PartyID(3),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if err := protovalidate.Validate(res.Msg); err != nil {
			t.Errorf("response breaks its rules: %v", err)
		}
		var got []string
		for _, n := range res.Msg.GetImprovements() {
			got = append(got, n.GetImprovementId()+"="+n.GetOwnershipShare())
		}
		want := []string{tu.ImprovementID(2) + "=0.5000", tu.ImprovementID(3) + "=1.0000"}
		if !slices.Equal(got, want) || res.Msg.GetPageInfo().GetHasNextPage() {
			t.Errorf("party 3 holds %v (%v), want %v on one page", got, res.Msg.GetPageInfo(), want)
		}
	})

	t.Run("neighborhoods", func(t *testing.T) {
		// Over Connect GET: the RPCs are NO_SIDE_EFFECTS.
		nbhds := neighborhoodsv1connect.NewNeighborhoodsServiceClient(httpClient, gatewayURL, connect.WithHTTPGet())
		defs, err := nbhds.GetNeighborhoodDefinitions(ctx, authed(token, &neighborhoodsv1.GetNeighborhoodDefinitionsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		for n, name := range map[int]string{tu.DistrictDefinition: "Fixture districts", tu.WardDefinition: "Fixture wards"} {
			if d := defs.Msg.NeighborhoodDefinitions[tu.NeighborhoodDefinitionID(n)]; d.GetName() != name || d.GetEtag() == "" {
				t.Errorf("definition %d = %v", n, d)
			}
		}

		wards := tu.NeighborhoodDefinitionID(tu.WardDefinition)
		res, err := nbhds.GetNeighborhoods(ctx, authed(token, &neighborhoodsv1.GetNeighborhoodsRequest{
			NeighborhoodDefinitionId: &wards,
		}))
		if err != nil {
			t.Fatal(err)
		}
		got := slices.Sorted(maps.Keys(res.Msg.Neighborhoods))
		for id, n := range res.Msg.Neighborhoods {
			if n.GetNeighborhoodDefinitionId() != wards {
				t.Errorf("neighborhood %s has definition %q, want the wards", id, n.GetNeighborhoodDefinitionId())
			}
		}
		want := []string{tu.NeighborhoodID(tu.WardANeighborhood), tu.NeighborhoodID(tu.WardNorthNeighborhood)}
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("neighborhoods for the wards = %v, want %v", got, want)
		}

		p, err := parcels.GetParcelsWithImprovementSummaryByParcelId(ctx, authed(token, &parcelsv1.GetParcelsWithImprovementSummaryByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(3)}, NeighborhoodDefinitionId: &wards,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got := p.Msg.Parcels[tu.ParcelID(3)].GetParcelDetails().GetNeighborhoodId(); got != tu.NeighborhoodID(tu.WardANeighborhood) {
			t.Errorf("parcel 3 ward = %q", got)
		}

		pn, err := nbhds.GetParcelNeighborhoodsByParcelId(ctx, authed(token, &neighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest{
			ParcelIds: []string{tu.ParcelID(3)}, NeighborhoodDefinitionId: &wards,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if rows := pn.Msg.ParcelNeighborhoods; len(rows) != 1 || rows[0].GetNeighborhoodId() != tu.NeighborhoodID(tu.WardANeighborhood) ||
			rows[0].GetEtag() == "" || rows[0].GetLegalValidFrom() == nil || rows[0].LegalValidTo != nil {
			t.Errorf("parcel 3's ward rows = %v", rows)
		}
	})

	t.Run("neighborhood writes", func(t *testing.T) {
		nbhds := neighborhoodsv1connect.NewNeighborhoodsServiceClient(httpClient, gatewayURL)
		definitions := func() map[string]*neighborhoodsv1.NeighborhoodDefinition {
			t.Helper()
			res, err := nbhds.GetNeighborhoodDefinitions(ctx, authed(token, &neighborhoodsv1.GetNeighborhoodDefinitionsRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.NeighborhoodDefinitions
		}
		neighborhoodsOf := func(def string) map[string]*neighborhoodsv1.Neighborhood {
			t.Helper()
			res, err := nbhds.GetNeighborhoods(ctx, authed(token, &neighborhoodsv1.GetNeighborhoodsRequest{NeighborhoodDefinitionId: &def}))
			if err != nil {
				t.Fatal(err)
			}
			return res.Msg.Neighborhoods
		}
		// A run that failed part-way may have left its definitions behind,
		// with parcel 3 assigned under one by the next case.
		for id, d := range definitions() {
			if strings.HasPrefix(d.GetName(), "Smoke ") {
				_, err := nbhds.DeleteParcelNeighborhood(ctx, authed(token, &neighborhoodsv1.DeleteParcelNeighborhoodRequest{
					ParcelId: tu.ParcelID(3), NeighborhoodDefinitionId: id,
				}))
				if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
					t.Fatalf("delete a leftover assignment: %v", err)
				}
				for nid := range neighborhoodsOf(id) {
					if _, err := nbhds.DeleteNeighborhood(ctx, authed(token, &neighborhoodsv1.DeleteNeighborhoodRequest{NeighborhoodId: nid})); err != nil {
						t.Fatalf("delete a leftover neighborhood: %v", err)
					}
				}
				if _, err := nbhds.DeleteNeighborhoodDefinition(ctx, authed(token, &neighborhoodsv1.DeleteNeighborhoodDefinitionRequest{NeighborhoodDefinitionId: id})); err != nil {
					t.Fatalf("delete a leftover %q: %v", d.GetName(), err)
				}
			}
		}

		def, err := nbhds.CreateNeighborhoodDefinition(ctx, authed(token, &neighborhoodsv1.CreateNeighborhoodDefinitionRequest{
			Fields: &neighborhoodsv1.NeighborhoodDefinitionFields{Name: new(" Smoke zones ")},
		}))
		if err != nil {
			t.Fatal(err)
		}
		defID := def.Msg.GetNeighborhoodDefinition().GetId()
		if d := definitions()[defID]; d.GetName() != "Smoke zones" || d.GetEtag() != def.Msg.GetNeighborhoodDefinition().GetEtag() {
			t.Errorf("read back %v; want Smoke zones, trimmed, with the create's etag", d)
		}
		correctedDef, err := nbhds.CorrectNeighborhoodDefinition(ctx, authed(token, &neighborhoodsv1.CorrectNeighborhoodDefinitionRequest{
			NeighborhoodDefinitionId: defID,
			Fields:                   &neighborhoodsv1.NeighborhoodDefinitionFields{Name: new("Smoke school zones")},
			UpdateMask:               &fieldmaskpb.FieldMask{Paths: []string{"name"}},
			Etag:                     new(def.Msg.GetNeighborhoodDefinition().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}

		// North Fixture is free in the new definition.
		n, err := nbhds.CreateNeighborhood(ctx, authed(token, &neighborhoodsv1.CreateNeighborhoodRequest{
			NeighborhoodDefinitionId: defID,
			Fields:                   &neighborhoodsv1.NeighborhoodFields{Name: new("North Fixture")},
		}))
		if err != nil {
			t.Fatal(err)
		}
		nid := n.Msg.GetNeighborhood().GetId()
		corrected, err := nbhds.CorrectNeighborhood(ctx, authed(token, &neighborhoodsv1.CorrectNeighborhoodRequest{
			NeighborhoodId: nid,
			Fields:         &neighborhoodsv1.NeighborhoodFields{Name: new("North Smoke")},
			UpdateMask:     &fieldmaskpb.FieldMask{Paths: []string{"name"}},
			Etag:           new(n.Msg.GetNeighborhood().GetEtag()),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got := neighborhoodsOf(defID); len(got) != 1 || got[nid].GetName() != "North Smoke" ||
			got[nid].GetNeighborhoodDefinitionId() != defID || got[nid].GetEtag() != corrected.Msg.GetNeighborhood().GetEtag() {
			t.Errorf("the definition's neighborhoods = %v; want North Smoke alone", got)
		}

		_, err = nbhds.DeleteNeighborhoodDefinition(ctx, authed(token, &neighborhoodsv1.DeleteNeighborhoodDefinitionRequest{NeighborhoodDefinitionId: defID}))
		if connect.CodeOf(err) != connect.CodeFailedPrecondition {
			t.Errorf("deleting a definition with a neighborhood: %v; want FailedPrecondition", err)
		}
		if _, err := nbhds.DeleteNeighborhood(ctx, authed(token, &neighborhoodsv1.DeleteNeighborhoodRequest{
			NeighborhoodId: nid, Etag: new(corrected.Msg.GetNeighborhood().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		if _, err := nbhds.DeleteNeighborhoodDefinition(ctx, authed(token, &neighborhoodsv1.DeleteNeighborhoodDefinitionRequest{
			NeighborhoodDefinitionId: defID, Etag: new(correctedDef.Msg.GetNeighborhoodDefinition().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		if _, ok := definitions()[defID]; ok {
			t.Error("the definition is still there")
		}
	})

	t.Run("parcel neighborhood writes", func(t *testing.T) {
		nbhds := neighborhoodsv1connect.NewNeighborhoodsServiceClient(httpClient, gatewayURL)
		// The neighborhood writes case above clears what a failed run of this
		// one leaves behind: its names start with "Smoke ".
		def, err := nbhds.CreateNeighborhoodDefinition(ctx, authed(token, &neighborhoodsv1.CreateNeighborhoodDefinitionRequest{
			Fields: &neighborhoodsv1.NeighborhoodDefinitionFields{Name: new("Smoke assignment areas")},
		}))
		if err != nil {
			t.Fatal(err)
		}
		defID := def.Msg.GetNeighborhoodDefinition().GetId()
		var nbhdIDs []string
		for _, name := range []string{"Smoke first", "Smoke second"} {
			n, err := nbhds.CreateNeighborhood(ctx, authed(token, &neighborhoodsv1.CreateNeighborhoodRequest{
				NeighborhoodDefinitionId: defID, Fields: &neighborhoodsv1.NeighborhoodFields{Name: new(name)},
			}))
			if err != nil {
				t.Fatal(err)
			}
			nbhdIDs = append(nbhdIDs, n.Msg.GetNeighborhood().GetId())
		}
		y := func(year int) *timestamppb.Timestamp {
			return timestamppb.New(time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC))
		}

		// Parcel 3 is in the first from 2021, and moves to the second in 2022.
		created, err := nbhds.CreateParcelNeighborhood(ctx, authed(token, &neighborhoodsv1.CreateParcelNeighborhoodRequest{
			ParcelId: tu.ParcelID(3), NeighborhoodId: nbhdIDs[0], EffectiveFrom: y(2021),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := nbhds.ChangeParcelNeighborhood(ctx, authed(token, &neighborhoodsv1.ChangeParcelNeighborhoodRequest{
			ParcelId: tu.ParcelID(3), NeighborhoodDefinitionId: defID, NeighborhoodId: nbhdIDs[1],
			EffectiveFrom: y(2022), Etag: new(created.Msg.GetParcelNeighborhood().GetEtag()),
		})); err != nil {
			t.Fatal(err)
		}
		for i, at := range []int{2021, 2022} {
			res, err := nbhds.GetParcelNeighborhoodsByParcelId(ctx, authed(token, &neighborhoodsv1.GetParcelNeighborhoodsByParcelIdRequest{
				ParcelIds: []string{tu.ParcelID(3)}, NeighborhoodDefinitionId: &defID, LegalAsOf: timestamppb.New(y(at).AsTime().AddDate(0, 6, 0)),
			}))
			if err != nil {
				t.Fatal(err)
			}
			if rows := res.Msg.ParcelNeighborhoods; len(rows) != 1 || rows[0].GetNeighborhoodId() != nbhdIDs[i] {
				t.Errorf("parcel 3 in %d = %v; want neighborhood %d", at, rows, i+1)
			}
		}
		// The timeline, then the neighborhoods, which only history refers to
		// now, then the definition: a re-run leaves nothing behind.
		if _, err := nbhds.DeleteParcelNeighborhood(ctx, authed(token, &neighborhoodsv1.DeleteParcelNeighborhoodRequest{
			ParcelId: tu.ParcelID(3), NeighborhoodDefinitionId: defID,
		})); err != nil {
			t.Fatal(err)
		}
		for _, id := range nbhdIDs {
			if _, err := nbhds.DeleteNeighborhood(ctx, authed(token, &neighborhoodsv1.DeleteNeighborhoodRequest{NeighborhoodId: id})); err != nil {
				t.Fatalf("delete a neighborhood only history refers to: %v", err)
			}
		}
		if _, err := nbhds.DeleteNeighborhoodDefinition(ctx, authed(token, &neighborhoodsv1.DeleteNeighborhoodDefinitionRequest{NeighborhoodDefinitionId: defID})); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("instance metadata", func(t *testing.T) {
		inst := instancev1connect.NewInstanceServiceClient(httpClient, gatewayURL)
		res, err := inst.GetInstanceMetadata(ctx, connect.NewRequest(&instancev1.GetInstanceMetadataRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		if res.Msg.GetAuthIssuerUrl() != issuerURL {
			t.Errorf("auth issuer %q, want %q", res.Msg.GetAuthIssuerUrl(), issuerURL)
		}
		if res.Msg.GetMetadata().GetFields()["name"].GetStringValue() == "" {
			t.Errorf("metadata = %v", res.Msg.GetMetadata())
		}
	})

	// job-runner runs retention every scheduler check (10 s) in compose.
	t.Run("operations", func(t *testing.T) {
		ops := operationsv1connect.NewOperationsServiceClient(httpClient, gatewayURL, connect.WithHTTPGet())
		kind := "core.operation_retention"
		succeeded := operationsv1.State_STATE_SUCCEEDED
		var found *operationsv1.Operation
		deadline := time.Now().Add(30 * time.Second)
		for found == nil {
			res, err := ops.ListOperations(ctx, authed(token, &operationsv1.ListOperationsRequest{Kind: &kind, State: &succeeded}))
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Msg.Operations) > 0 {
				found = res.Msg.Operations[0]
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("no core.operation_retention operation succeeded within 30 s")
			}
			time.Sleep(time.Second)
		}
		if !found.GetDone() || found.GetKind() != kind || found.EndTime == nil || found.GetError() != nil {
			t.Errorf("listed retention operation: %+v", found)
		}

		got, err := ops.GetOperation(ctx, authed(token, &operationsv1.GetOperationRequest{Id: found.GetId()}))
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(got.Msg.Operation, found) {
			t.Errorf("GetOperation = %+v; want the listed %+v", got.Msg.Operation, found)
		}

		_, err = ops.CancelOperation(ctx, authed(token, &operationsv1.CancelOperationRequest{Id: "0b5e1c4e-3f6a-4c1d-9a63-5d2f1b7c8e90"}))
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Errorf("CancelOperation of an unknown ID: %v; want NotFound", err)
		}
	})
}

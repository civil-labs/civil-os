//go:build integration

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/genproto/googleapis/type/latlng"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the address writes (docs/archive/address-writes/spec.md, acceptance
// criteria 1, 2 and 6).

var (
	y2019 = time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	y2020 = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	y2021 = time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	y2023 = tu.HistoryChange
)

func startAddressWriter(t *testing.T) (addressesv1connect.AddressesWriteServiceClient, *pgxpool.Pool) {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	srv := httptest.NewServer(newHandler(pool, slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return addressesv1connect.NewAddressesWriteServiceClient(http.DefaultClient, srv.URL), pool
}

func withTrace[T any](msg *T) *connect.Request[T] {
	req := connect.NewRequest(msg)
	req.Header().Set("traceparent", traceparent)
	return req
}

// codeOK stands for success where a test expects a code.
const codeOK connect.Code = 0

func mask(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

// snapshot is every attribute row of an address, with its system version,
// and its history count, so a test can check that a rejected write changed
// nothing.
func snapshot(t *testing.T, pool *pgxpool.Pool, publicID string) string {
	t.Helper()
	var rows string
	var history int
	err := pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(aa::text, E'\n' ORDER BY lower(aa.legal_valid_range) NULLS FIRST), ''),
		       (SELECT count(*) FROM core.address_attributes_history h WHERE h.address_id = a.address_id)
		FROM core.addresses a
		LEFT JOIN core.address_attributes aa ON aa.address_id = a.address_id
		WHERE a.public_id = $1
		GROUP BY a.address_id`, publicID).Scan(&rows, &history)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%s\nhistory %d", rows, history)
}

// storedRow is one attribute row as stored, for checking a write's effect.
type storedRow struct {
	from, to                   *time.Time
	formatted                  string
	line1, line2, postal, area *string
	hasCoordinates             bool
	traceID                    string
}

func storedRows(t *testing.T, pool *pgxpool.Pool, publicID string) []storedRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT lower(aa.legal_valid_range), upper(aa.legal_valid_range), aa.formatted_address,
		       aa.address_line_1, aa.address_line_2, aa.postal_code, ar.code,
		       aa.coordinates IS NOT NULL, aa.trace_id
		FROM core.address_attributes aa
		JOIN core.addresses a ON a.address_id = aa.address_id
		LEFT JOIN core.administrative_areas ar ON ar.administrative_area_id = aa.administrative_area_id
		WHERE a.public_id = $1
		ORDER BY lower(aa.legal_valid_range) NULLS FIRST`, publicID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []storedRow
	for rows.Next() {
		var r storedRow
		if err := rows.Scan(&r.from, &r.to, &r.formatted, &r.line1, &r.line2, &r.postal, &r.area,
			&r.hasCoordinates, &r.traceID); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func historyRows(t *testing.T, pool *pgxpool.Pool, publicID string) int {
	t.Helper()
	var n int
	err := pool.QueryRow(context.Background(), `
		SELECT count(*) FROM core.address_attributes_history h
		JOIN core.addresses a ON a.address_id = h.address_id WHERE a.public_id = $1`, publicID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func timeEq(got *timestamppb.Timestamp, want *time.Time) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return got.AsTime().Equal(*want)
}

// checkBounds checks an address's legal bounds, and that its etag names the
// row starting at from.
func checkBounds(t *testing.T, label string, a *addressesv1.Address, from, to *time.Time) {
	t.Helper()
	if !timeEq(a.LegalValidFrom, from) || !timeEq(a.LegalValidTo, to) {
		t.Errorf("%s: bounds [%v, %v), want [%v, %v)", label, a.LegalValidFrom, a.LegalValidTo, from, to)
	}
	gotFrom, _, err := etag.Decode(etag.KindAddress, a.GetEtag())
	if err != nil {
		t.Fatalf("%s: etag %q: %v", label, a.GetEtag(), err)
	}
	if (gotFrom == nil) != (from == nil) || (from != nil && !gotFrom.Equal(*from)) {
		t.Errorf("%s: etag names the row starting %v, want %v", label, gotFrom, from)
	}
}

// etagOf returns the etag a read at legal time at would give address id.
func etagOf(t *testing.T, pool *pgxpool.Pool, id string, at time.Time) string {
	t.Helper()
	var from *time.Time
	var version time.Time
	err := pool.QueryRow(context.Background(), `
		SELECT lower(aa.legal_valid_range), aa.system_updated_at
		FROM core.address_attributes aa JOIN core.addresses a ON a.address_id = aa.address_id
		WHERE a.public_id = $1 AND aa.legal_valid_range @> $2::timestamptz`, id, at).Scan(&from, &version)
	if err != nil {
		t.Fatal(err)
	}
	return etag.Encode(etag.KindAddress, from, version)
}

func TestCreateAddress(t *testing.T) {
	c, pool := startAddressWriter(t)
	ctx := context.Background()

	res, err := c.CreateAddress(ctx, withTrace(&addressesv1.CreateAddressRequest{
		Fields: &addressesv1.AddressFields{
			AddressLine_1:        ptr("12  Test   Lane"),
			Locality:             ptr("Testville"),
			PostalCode:           ptr("ZZ000"),
			AdministrativeAreaId: ptr(tu.FixtureID(tu.AdministrativeAreaPrefix, 1)),
			CountryId:            ptr(tu.FixtureID(tu.CountryPrefix, 1)),
			Coordinates:          &latlng.LatLng{Latitude: -40.5, Longitude: -140.25},
		},
		EffectiveFrom: timestamppb.New(y2020),
		LegacyId:      ptr("TEST-CREATE-1"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	a := res.Msg.GetAddress()
	if a.GetAddressId() == "" {
		t.Fatal("no address ID returned")
	}
	checkBounds(t, "created", a, &y2020, nil)
	if got := a.GetFormattedAddress(); got != "12 Test Lane, Testville ZZ-FX ZZ000" {
		t.Errorf("formatted address = %q", got)
	}
	if a.GetAddressLine_1() != "12  Test   Lane" {
		t.Errorf("address_line_1 = %q, want it stored as sent", a.GetAddressLine_1())
	}
	if a.GetCountry().GetId() != tu.FixtureID(tu.CountryPrefix, 1) || a.GetAdministrativeArea().GetCode() != "ZZ-FX" {
		t.Errorf("references: country %v, area %v", a.GetCountry(), a.GetAdministrativeArea())
	}
	if cd := a.GetCoordinates(); cd.GetLatitude() != -40.5 || cd.GetLongitude() != -140.25 {
		t.Errorf("coordinates = %v", cd)
	}
	if a.AddressLine_2 != nil || a.Sublocality != nil {
		t.Errorf("unset fields aren't null: %v", a)
	}

	rows := storedRows(t, pool, a.GetAddressId())
	if len(rows) != 1 || rows[0].to != nil || rows[0].traceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("stored rows = %+v, want one open row with the request's trace ID", rows)
	}
	if got := a.GetEtag(); got != etagOf(t, pool, a.GetAddressId(), y2021) {
		t.Errorf("returned etag %q differs from a read's", got)
	}

	// A sent formatted address is kept.
	res, err = c.CreateAddress(ctx, withTrace(&addressesv1.CreateAddressRequest{
		Fields:        &addressesv1.AddressFields{FormattedAddress: ptr("Custom"), AddressLine_1: ptr("1 A St")},
		EffectiveFrom: timestamppb.New(y2020),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Msg.GetAddress().GetFormattedAddress(); got != "Custom" {
		t.Errorf("formatted address = %q, want the one sent", got)
	}
}

func TestCreateAddressErrors(t *testing.T) {
	c, pool := startAddressWriter(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE core.addresses SET is_voided = true, voided_at = now() WHERE public_id = $1`,
		tu.AddressID(7)); err != nil {
		t.Fatal(err)
	}
	fields := &addressesv1.AddressFields{AddressLine_1: ptr("1 A St")}
	cases := []struct {
		name string
		req  *addressesv1.CreateAddressRequest
		want connect.Code
	}{
		{"legacy_id in use", &addressesv1.CreateAddressRequest{Fields: fields, EffectiveFrom: timestamppb.New(y2020), LegacyId: ptr("FX-ADDR-3")}, connect.CodeAlreadyExists},
		{"voided address's legacy_id", &addressesv1.CreateAddressRequest{Fields: fields, EffectiveFrom: timestamppb.New(y2020), LegacyId: ptr("FX-ADDR-7")}, connect.CodeAlreadyExists},
		{"unknown country", &addressesv1.CreateAddressRequest{Fields: &addressesv1.AddressFields{AddressLine_1: ptr("1 A St"), CountryId: ptr(tu.MissingID)}, EffectiveFrom: timestamppb.New(y2020)}, connect.CodeInvalidArgument},
		{"unknown area", &addressesv1.CreateAddressRequest{Fields: &addressesv1.AddressFields{AddressLine_1: ptr("1 A St"), AdministrativeAreaId: ptr(tu.MissingID)}, EffectiveFrom: timestamppb.New(y2020)}, connect.CodeInvalidArgument},
		{"nothing to build from", &addressesv1.CreateAddressRequest{Fields: &addressesv1.AddressFields{Sublocality: ptr("North")}, EffectiveFrom: timestamppb.New(y2020)}, connect.CodeInvalidArgument},
		{"no effective_from", &addressesv1.CreateAddressRequest{Fields: fields}, connect.CodeInvalidArgument},
	}
	var before int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM core.addresses`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := c.CreateAddress(ctx, withTrace(tt.req))
			if code := connect.CodeOf(err); code != tt.want {
				t.Errorf("got %v (%v), want %v", code, err, tt.want)
			}
		})
	}
	var after int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM core.addresses`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("rejected creates left %d addresses", after-before)
	}
}

func TestCorrectAddress(t *testing.T) {
	c, pool := startAddressWriter(t)
	ctx := context.Background()
	id := tu.AddressID(tu.HistoricalAddress)
	before := storedRows(t, pool, id)
	history := historyRows(t, pool, id)

	// Correct the [2020, 2023) row: a new postal code, and line 1 cleared.
	res, err := c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId:  id,
		Fields:     &addressesv1.AddressFields{PostalCode: ptr("ZZ999"), Locality: ptr("Ignored")},
		UpdateMask: mask("postal_code", "address_line_1"),
		LegalAsOf:  timestamppb.New(y2021),
	}))
	if err != nil {
		t.Fatal(err)
	}
	a := res.Msg.GetAddress()
	checkBounds(t, "corrected", a, &y2020, &y2023)
	if a.GetPostalCode() != "ZZ999" || a.AddressLine_1 != nil || a.GetLocality() != "Testville" {
		t.Errorf("corrected = %v, want the new postal code, no line 1, locality unchanged", a)
	}
	// Line 1 and the postal code are parts, so the formatted address is rebuilt.
	if got := a.GetFormattedAddress(); got != "Testville ZZ-FX ZZ999" {
		t.Errorf("formatted address = %q", got)
	}

	after := storedRows(t, pool, id)
	if len(after) != 2 || !after[0].from.Equal(*before[0].from) || !after[0].to.Equal(*before[0].to) {
		t.Errorf("bounds changed: %+v", after)
	}
	if !reflect.DeepEqual(after[1], before[1]) {
		t.Errorf("the [2023, ∞) row changed:\n before %+v\n after  %+v", before[1], after[1])
	}
	if got := historyRows(t, pool, id); got != history+1 {
		t.Errorf("history rows %d, want %d", got, history+1)
	}
	var oldLine string
	if err := pool.QueryRow(ctx, `
		SELECT h.address_line_1 FROM core.address_attributes_history h
		JOIN core.addresses a ON a.address_id = h.address_id
		WHERE a.public_id = $1 ORDER BY h.address_attribute_history_id DESC LIMIT 1`, id).Scan(&oldLine); err != nil {
		t.Fatal(err)
	}
	if oldLine != "5 Old Fixture Way" {
		t.Errorf("history keeps line 1 %q, want the old value", oldLine)
	}

	// Without legal_as_of, the row valid now is corrected.
	res, err = c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{Sublocality: ptr("North")}, UpdateMask: mask("sublocality"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "corrected now", res.Msg.GetAddress(), &y2023, nil)
	if got := res.Msg.GetAddress(); got.GetSublocality() != "North" || got.GetFormattedAddress() != "5 Fixture Way, Testville ZZ000" {
		t.Errorf("corrected now = %v, want sublocality set and the formatted address kept", got)
	}
}

func TestCorrectAddressFormatted(t *testing.T) {
	c, _ := startAddressWriter(t)
	ctx := context.Background()
	id := tu.AddressID(3)
	correct := func(f *addressesv1.AddressFields, paths ...string) string {
		t.Helper()
		res, err := c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{AddressId: id, Fields: f, UpdateMask: mask(paths...)}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetAddress().GetFormattedAddress()
	}
	if got := correct(&addressesv1.AddressFields{FormattedAddress: ptr("Custom")}, "formatted_address"); got != "Custom" {
		t.Errorf("custom value: %q", got)
	}
	if got := correct(&addressesv1.AddressFields{Coordinates: &latlng.LatLng{Latitude: 1, Longitude: 2}}, "coordinates"); got != "Custom" {
		t.Errorf("after a coordinates edit: %q, want the custom value kept", got)
	}
	if got := correct(&addressesv1.AddressFields{FormattedAddress: ptr("Ignored")}, "coordinates"); got != "Custom" {
		t.Errorf("a formatted address not in the mask was written: %q", got)
	}
	if got := correct(&addressesv1.AddressFields{AddressLine_1: ptr("3 New Way"), FormattedAddress: ptr("Mine")}, "address_line_1", "formatted_address"); got != "Mine" {
		t.Errorf("a part and a custom value: %q, want the one sent", got)
	}
	if got := correct(&addressesv1.AddressFields{AddressLine_1: ptr("4 New Way")}, "address_line_1"); got != "4 New Way, Testville ZZ-FX ZZ000" {
		t.Errorf("after a line 1 edit: %q, want it rebuilt", got)
	}
	if got := correct(&addressesv1.AddressFields{FormattedAddress: ptr("")}, "formatted_address"); got != "" {
		t.Errorf("an empty value: %q, want it stored as sent", got)
	}
	if got := correct(&addressesv1.AddressFields{}, "formatted_address"); got != "4 New Way, Testville ZZ-FX ZZ000" {
		t.Errorf("named without a value: %q, want it rebuilt", got)
	}
	// The area's code comes from the stored row when the area isn't masked,
	// and goes when the area is cleared.
	if got := correct(&addressesv1.AddressFields{}, "administrative_area_id"); got != "4 New Way, Testville ZZ000" {
		t.Errorf("area cleared: %q", got)
	}
}

func TestCorrectAddressErrors(t *testing.T) {
	c, pool := startAddressWriter(t)
	ctx := context.Background()
	id := tu.AddressID(tu.HistoricalAddress)
	if _, err := pool.Exec(ctx, `UPDATE core.addresses SET is_voided = true, voided_at = now() WHERE public_id = $1`,
		tu.AddressID(7)); err != nil {
		t.Fatal(err)
	}
	f := &addressesv1.AddressFields{PostalCode: ptr("ZZ111")}
	cases := []struct {
		name string
		req  *addressesv1.CorrectAddressRequest
		want connect.Code
	}{
		{"unknown address", &addressesv1.CorrectAddressRequest{AddressId: tu.MissingID, Fields: f, UpdateMask: mask("postal_code")}, connect.CodeNotFound},
		{"voided address", &addressesv1.CorrectAddressRequest{AddressId: tu.AddressID(7), Fields: f, UpdateMask: mask("postal_code")}, connect.CodeNotFound},
		{"no mask", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: f}, connect.CodeInvalidArgument},
		{"empty mask", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: f, UpdateMask: mask()}, connect.CodeInvalidArgument},
		{"unknown path", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: f, UpdateMask: mask("postal_code", "zip")}, connect.CodeInvalidArgument},
		{"sub-path", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: f, UpdateMask: mask("coordinates.latitude")}, connect.CodeInvalidArgument},
		{"before the first row", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: f, UpdateMask: mask("postal_code"), LegalAsOf: timestamppb.New(y2019)}, connect.CodeFailedPrecondition},
		{"unknown country", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: &addressesv1.AddressFields{CountryId: ptr(tu.MissingID)}, UpdateMask: mask("country_id")}, connect.CodeInvalidArgument},
		{"nothing to build from", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: &addressesv1.AddressFields{}, UpdateMask: mask("address_line_1", "locality", "administrative_area_id", "postal_code")}, connect.CodeInvalidArgument},
		{"malformed etag", &addressesv1.CorrectAddressRequest{AddressId: id, Fields: f, UpdateMask: mask("postal_code"), Etag: ptr("v1.nope")}, connect.CodeInvalidArgument},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			before := snapshot(t, pool, id)
			_, err := c.CorrectAddress(ctx, withTrace(tt.req))
			if code := connect.CodeOf(err); code != tt.want {
				t.Errorf("got %v (%v), want %v", code, err, tt.want)
			}
			if after := snapshot(t, pool, id); after != before {
				t.Errorf("a rejected correction changed address 5:\n before %s\n after  %s", before, after)
			}
		})
	}
}

// Acceptance criterion 6, for Correct.
func TestCorrectAddressEtag(t *testing.T) {
	c, pool := startAddressWriter(t)
	ctx := context.Background()
	id := tu.AddressID(tu.HistoricalAddress)
	correct := func(at time.Time, token string) error {
		t.Helper()
		_, err := c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
			AddressId: id, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ" + token[len(token)-3:])},
			UpdateMask: mask("postal_code"), LegalAsOf: timestamppb.New(at), Etag: &token,
		}))
		return err
	}
	expect := func(label string, err error, want connect.Code) {
		t.Helper()
		code := codeOK
		if err != nil {
			code = connect.CodeOf(err)
		}
		if code != want {
			t.Errorf("%s: got %v (%v), want %v", label, code, err, want)
		}
	}

	current := etagOf(t, pool, id, time.Now())
	early := etagOf(t, pool, id, y2021)

	// The wrong row's etag, unchanged: FailedPrecondition, and nothing changes.
	before := snapshot(t, pool, id)
	expect("current etag on a 2021 correction", correct(y2021, current), connect.CodeFailedPrecondition)
	if snapshot(t, pool, id) != before {
		t.Error("a rejected correction changed the address")
	}

	expect("current etag", correct(time.Now(), current), codeOK)
	before = snapshot(t, pool, id)
	expect("the same etag again", correct(time.Now(), current), connect.CodeAborted)
	if snapshot(t, pool, id) != before {
		t.Error("an aborted correction changed the address")
	}

	// An edit to the [2023, ∞) row doesn't make the [2020, 2023) etag stale.
	expect("2021 etag after the current row changed", correct(y2021, early), codeOK)

	// No etag: the last write wins.
	_, err := c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ000")}, UpdateMask: mask("postal_code"),
	}))
	expect("no etag", err, codeOK)

	// The etag a write returns is the one a read would give.
	res, err := c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ001")}, UpdateMask: mask("postal_code"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := res.Msg.GetAddress().GetEtag(), etagOf(t, pool, id, time.Now()); got != want {
		t.Errorf("returned etag %q, a read gives %q", got, want)
	}
	expect("the returned etag", correct(time.Now(), res.Msg.GetAddress().GetEtag()), codeOK)
}

// A row unbounded below can be corrected with its etag
// (docs/archive/address-writes/plan.md, finding 3).
func TestCorrectAddressUnboundedStart(t *testing.T) {
	c, pool := startAddressWriter(t)
	ctx := context.Background()
	id := tu.AddressID(3)
	if _, err := pool.Exec(ctx, `
		UPDATE core.address_attributes aa SET legal_valid_range = tstzrange(NULL, NULL)
		FROM core.addresses a WHERE a.address_id = aa.address_id AND a.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	token := etagOf(t, pool, id, y2019)
	res, err := c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ123")}, UpdateMask: mask("postal_code"),
		LegalAsOf: timestamppb.New(time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)), Etag: &token,
	}))
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "unbounded", res.Msg.GetAddress(), nil, nil)
	if !strings.HasSuffix(res.Msg.GetAddress().GetFormattedAddress(), "ZZ123") {
		t.Errorf("formatted address = %q", res.Msg.GetAddress().GetFormattedAddress())
	}
}

func TestAddressWriteWithoutTraceparent(t *testing.T) {
	c, pool := startAddressWriter(t)
	res, err := c.CreateAddress(context.Background(), connect.NewRequest(&addressesv1.CreateAddressRequest{
		Fields: &addressesv1.AddressFields{AddressLine_1: ptr("1 A St")}, EffectiveFrom: timestamppb.New(y2020),
	}))
	if err != nil {
		t.Fatal(err)
	}
	rows := storedRows(t, pool, res.Msg.GetAddress().GetAddressId())
	if got := rows[0].traceID; len(got) != 32 || got == "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("trace_id = %q, want a generated 32-character ID", got)
	}
}

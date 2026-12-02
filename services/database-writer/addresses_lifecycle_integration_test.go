//go:build integration

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/addressrow"
	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1/addressesv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for ChangeAddress, RetireAddress and VoidAddress
// (docs/archive/address-writes/spec.md, acceptance criteria 3–6).

var (
	y2024 = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	y2025 = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	y2026 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	y2030 = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
)

// readAt reads an address at legal time t with the reader's query, or nil
// when a read would leave it out.
func readAt(t *testing.T, pool *pgxpool.Pool, id string, at time.Time) *addressesv1.Address {
	t.Helper()
	a, err := addressrow.Scan(pool.QueryRow(context.Background(), `
		SELECT `+addressrow.Columns+`
		FROM core.addresses a
		JOIN core.address_attributes aa ON aa.address_id = a.address_id AND aa.legal_valid_range @> $1::timestamptz`+
		addressrow.Joins+`
		WHERE NOT a.is_voided AND a.public_id = $2`, at, id))
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// rowBounds lists an address's rows as "[from, to)" strings, years only.
func rowBounds(t *testing.T, pool *pgxpool.Pool, id string) []string {
	t.Helper()
	var out []string
	for _, r := range storedRows(t, pool, id) {
		out = append(out, "["+year(r.from)+", "+year(r.to)+")")
	}
	return out
}

func year(t *time.Time) string {
	if t == nil {
		return "∞"
	}
	u := t.UTC()
	if u.Month() == 1 && u.Day() == 1 {
		return u.Format("2006")
	}
	return u.Format("2006-01-02")
}

func expectRows(t *testing.T, label string, pool *pgxpool.Pool, id string, want ...string) {
	t.Helper()
	if got := rowBounds(t, pool, id); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%s: rows %v, want %v", label, got, want)
	}
}

// expectCode checks err's code (codeOK: no error) and, when want is a
// failure, that the message mentions each of mentions.
func expectCode(t *testing.T, label string, err error, want connect.Code, mentions ...string) {
	t.Helper()
	code := codeOK
	if err != nil {
		code = connect.CodeOf(err)
	}
	if code != want {
		t.Errorf("%s: got %v (%v), want %v", label, code, err, want)
		return
	}
	for _, m := range mentions {
		if err == nil || !strings.Contains(err.Error(), m) {
			t.Errorf("%s: error %v doesn't mention %q", label, err, m)
		}
	}
}

type lifecycle struct {
	t    *testing.T
	c    addressesv1connect.AddressesWriteServiceClient
	pool *pgxpool.Pool
}

func (l lifecycle) change(id string, at time.Time, f *addressesv1.AddressFields, etag *string, paths ...string) (*addressesv1.Address, error) {
	l.t.Helper()
	res, err := l.c.ChangeAddress(context.Background(), withTrace(&addressesv1.ChangeAddressRequest{
		AddressId: id, Fields: f, UpdateMask: mask(paths...), EffectiveFrom: timestamppb.New(at), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAddress(), nil
}

func (l lifecycle) retire(id string, at time.Time, etag *string) (*addressesv1.Address, error) {
	l.t.Helper()
	res, err := l.c.RetireAddress(context.Background(), withTrace(&addressesv1.RetireAddressRequest{
		AddressId: id, EffectiveTo: timestamppb.New(at), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAddress(), nil
}

func (l lifecycle) void(id string, etag *string) error {
	l.t.Helper()
	_, err := l.c.VoidAddress(context.Background(), withTrace(&addressesv1.VoidAddressRequest{AddressId: id, Etag: etag}))
	return err
}

// shaped creates an address with address 5's rows, [2020, 2023) and
// [2023, ∞), that nothing refers to (docs/archive/address-writes/plan.md, finding 5).
func (l lifecycle) shaped() string {
	l.t.Helper()
	res, err := l.c.CreateAddress(context.Background(), withTrace(&addressesv1.CreateAddressRequest{
		Fields: &addressesv1.AddressFields{
			AddressLine_1: ptr("7 Old Test Way"), Locality: ptr("Testville"), PostalCode: ptr("ZZ000"),
		},
		EffectiveFrom: timestamppb.New(y2020),
	}))
	if err != nil {
		l.t.Fatal(err)
	}
	id := res.Msg.GetAddress().GetAddressId()
	if _, err := l.change(id, y2023, &addressesv1.AddressFields{AddressLine_1: ptr("7 Test Way")}, nil, "address_line_1"); err != nil {
		l.t.Fatal(err)
	}
	return id
}

func startLifecycle(t *testing.T) lifecycle {
	c, pool := startAddressWriter(t)
	return lifecycle{t, c, pool}
}

func TestChangeAddress(t *testing.T) {
	l := startLifecycle(t)
	id := tu.AddressID(tu.HistoricalAddress)
	history := historyRows(t, l.pool, id)

	a, err := l.change(id, y2021, &addressesv1.AddressFields{PostalCode: ptr("ZZ777")}, nil, "postal_code")
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "new row", a, &y2021, &y2023)
	expectRows(t, "after a change at 2021", l.pool, id, "[2020, 2021)", "[2021, 2023)", "[2023, ∞)")
	// Unmasked fields are copied from [2020, 2023); the postal code is a
	// part, so the formatted address is rebuilt.
	if a.GetAddressLine_1() != "5 Old Fixture Way" || a.Coordinates != nil || a.GetPostalCode() != "ZZ777" ||
		a.GetFormattedAddress() != "5 Old Fixture Way, Testville ZZ-FX ZZ777" {
		t.Errorf("new row = %v", a)
	}
	if got := readAt(t, l.pool, id, time.Date(2020, 6, 1, 0, 0, 0, 0, time.UTC)); got.GetPostalCode() != "ZZ000" {
		t.Errorf("the shrunk row's values changed: %v", got)
	}
	if got := historyRows(t, l.pool, id); got != history+1 {
		t.Errorf("history rows %d, want %d (the shrunk row)", got, history+1)
	}

	before := snapshot(t, l.pool, id)
	_, err = l.change(id, y2023, &addressesv1.AddressFields{PostalCode: ptr("ZZ888")}, nil, "postal_code")
	expectCode(t, "change at a row's start", err, connect.CodeFailedPrecondition, "CorrectAddress")
	_, err = l.change(id, y2021, &addressesv1.AddressFields{PostalCode: ptr("ZZ888")}, nil, "postal_code")
	expectCode(t, "the same change again", err, connect.CodeFailedPrecondition, "CorrectAddress")
	if snapshot(t, l.pool, id) != before {
		t.Error("a rejected change changed the address")
	}

	// A change scheduled in the future splits only the row containing it.
	a, err = l.change(id, y2030, &addressesv1.AddressFields{Sublocality: ptr("Future")}, nil, "sublocality")
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "future row", a, &y2030, nil)
	expectRows(t, "after a change at 2030", l.pool, id, "[2020, 2021)", "[2021, 2023)", "[2023, 2030)", "[2030, ∞)")
	if a.GetFormattedAddress() != "5 Fixture Way, Testville ZZ000" {
		t.Errorf("a sublocality change rebuilt the formatted address: %q", a.GetFormattedAddress())
	}
}

// A change dated in the past ends where the next recorded row begins, so it
// doesn't erase later changes.
func TestChangeAddressKeepsLaterRows(t *testing.T) {
	l := startLifecycle(t)
	id := l.shaped()
	a, err := l.change(id, y2021, &addressesv1.AddressFields{Locality: ptr("Oldtown")}, nil, "locality")
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "past change", a, &y2021, &y2023)
	if got := readAt(t, l.pool, id, y2024); got.GetLocality() != "Testville" {
		t.Errorf("the later row changed: %v", got)
	}
}

func TestChangeAddressReopens(t *testing.T) {
	l := startLifecycle(t)
	id := l.shaped()

	r, err := l.retire(id, y2025, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "retired row", r, &y2023, &y2025)
	if got := readAt(t, l.pool, id, y2026); got != nil {
		t.Errorf("a read after the retirement found %v", got)
	}

	a, err := l.change(id, y2026, &addressesv1.AddressFields{Locality: ptr("Newtown")}, nil, "locality")
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "reopened", a, &y2026, nil)
	if a.AddressLine_1 != nil || a.PostalCode != nil || a.GetLocality() != "Newtown" || a.GetFormattedAddress() != "Newtown" {
		t.Errorf("reopened row = %v, want only the locality, and a built formatted address", a)
	}

	// A change in the gap fills it up to the next row.
	mid := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	a, err = l.change(id, mid, &addressesv1.AddressFields{FormattedAddress: ptr("In the gap")}, nil, "formatted_address")
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "gap", a, &mid, &y2026)
	if a.GetFormattedAddress() != "In the gap" {
		t.Errorf("a sent formatted address wasn't kept: %q", a.GetFormattedAddress())
	}

	// A change before the first row extends the address back.
	a, err = l.change(id, y2019, &addressesv1.AddressFields{AddressLine_1: ptr("7 Older Way")}, nil, "address_line_1")
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "extended back", a, &y2019, &y2020)
	if a.GetFormattedAddress() != "7 Older Way" {
		t.Errorf("formatted address = %q", a.GetFormattedAddress())
	}
	expectRows(t, "final", l.pool, id, "[2019, 2020)", "[2020, 2023)", "[2023, 2025)", "[2025-06-01, 2026)", "[2026, ∞)")

	// Nothing to build a reopened row from, in the gap left at [2025, mid).
	_, err = l.change(id, time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC), &addressesv1.AddressFields{}, nil, "sublocality")
	expectCode(t, "a reopening change with nothing to build from", err, connect.CodeInvalidArgument)
}

func TestRetireAddress(t *testing.T) {
	l := startLifecycle(t)
	id := l.shaped()
	before := snapshot(t, l.pool, id)

	_, err := l.retire(id, y2021, nil)
	expectCode(t, "retire before a later row", err, connect.CodeFailedPrecondition, "2023")
	_, err = l.retire(id, y2023, nil)
	expectCode(t, "retire at a row's start", err, connect.CodeFailedPrecondition)
	_, err = l.retire(id, y2019, nil)
	expectCode(t, "retire before the address began", err, connect.CodeFailedPrecondition)
	if snapshot(t, l.pool, id) != before {
		t.Error("a rejected retirement changed the address")
	}

	if _, err := l.retire(id, y2025, nil); err != nil {
		t.Fatal(err)
	}
	expectRows(t, "retired", l.pool, id, "[2020, 2023)", "[2023, 2025)")
	_, err = l.retire(id, y2025, nil)
	expectCode(t, "retire twice", err, connect.CodeFailedPrecondition)

	// Parcel 5 refers to address 5 with no end.
	five := tu.AddressID(tu.HistoricalAddress)
	before = snapshot(t, l.pool, five)
	_, err = l.retire(five, y2025, nil)
	expectCode(t, "retire a referenced address", err, connect.CodeFailedPrecondition, tu.ParcelID(5))
	if snapshot(t, l.pool, five) != before {
		t.Error("a rejected retirement changed address 5")
	}
}

func TestVoidAddress(t *testing.T) {
	l := startLifecycle(t)
	ctx := context.Background()

	five := tu.AddressID(tu.HistoricalAddress)
	expectCode(t, "void a referenced address", l.void(five, nil), connect.CodeFailedPrecondition, tu.ParcelID(5))
	if readAt(t, l.pool, five, time.Now()) == nil {
		t.Fatal("a rejected void hid address 5")
	}

	// An address referred to only by a voided party can be voided.
	id := l.shaped()
	if _, err := l.pool.Exec(ctx, `
		WITH p AS (
			INSERT INTO core.parties (public_id, is_voided, voided_at, trace_id)
			VALUES (gen_random_uuid(), true, now(), 'test') RETURNING party_id
		)
		INSERT INTO core.party_attributes (party_id, name, address_id, legal_valid_range, trace_id)
		SELECT p.party_id, 'Voided Party', a.address_id, tstzrange('2020-01-01', NULL), 'test'
		FROM p, core.addresses a WHERE a.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	stale := etagOf(t, l.pool, id, y2021)
	if _, err := l.c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ555")}, UpdateMask: mask("postal_code"), LegalAsOf: timestamppb.New(y2021),
	})); err != nil {
		t.Fatal(err)
	}
	// Void ignores the etag's row, even a stale one.
	if err := l.void(id, &stale); err != nil {
		t.Fatalf("void: %v", err)
	}
	if got := readAt(t, l.pool, id, time.Now()); got != nil {
		t.Errorf("a voided address reads back as %v", got)
	}
	var voidedAt *time.Time
	var traceID string
	if err := l.pool.QueryRow(ctx, `SELECT voided_at, trace_id FROM core.addresses WHERE public_id = $1`, id).Scan(&voidedAt, &traceID); err != nil {
		t.Fatal(err)
	}
	if voidedAt == nil || traceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Errorf("voided_at %v, trace_id %q", voidedAt, traceID)
	}

	expectCode(t, "void twice", l.void(id, nil), connect.CodeNotFound)
	_, err := l.change(id, y2024, &addressesv1.AddressFields{PostalCode: ptr("ZZ1")}, nil, "postal_code")
	expectCode(t, "change a voided address", err, connect.CodeNotFound)
	_, err = l.retire(id, y2025, nil)
	expectCode(t, "retire a voided address", err, connect.CodeNotFound)
	_, err = l.c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ1")}, UpdateMask: mask("postal_code"),
	}))
	expectCode(t, "correct a voided address", err, connect.CodeNotFound)
	expectCode(t, "void an unknown address", l.void(tu.MissingID, nil), connect.CodeNotFound)
}

// Acceptance criterion 6, for Change and Retire.
func TestChangeRetireEtag(t *testing.T) {
	l := startLifecycle(t)
	id := tu.AddressID(tu.HistoricalAddress)
	current := etagOf(t, l.pool, id, time.Now())
	early := etagOf(t, l.pool, id, y2021)

	before := snapshot(t, l.pool, id)
	_, err := l.change(id, y2021, &addressesv1.AddressFields{PostalCode: ptr("ZZ1")}, &current, "postal_code")
	expectCode(t, "the current row's etag on a change at 2021", err, connect.CodeFailedPrecondition)
	if snapshot(t, l.pool, id) != before {
		t.Error("a rejected change changed the address")
	}

	if _, err := l.change(id, y2024, &addressesv1.AddressFields{PostalCode: ptr("ZZ2")}, &current, "postal_code"); err != nil {
		t.Fatalf("change with the right etag: %v", err)
	}
	// The [2023, ∞) row was split, so its etag is stale.
	before = snapshot(t, l.pool, id)
	_, err = l.change(id, y2023.AddDate(0, 6, 0), &addressesv1.AddressFields{PostalCode: ptr("ZZ3")}, &current, "postal_code")
	expectCode(t, "an etag from the split row", err, connect.CodeAborted)
	if snapshot(t, l.pool, id) != before {
		t.Error("an aborted change changed the address")
	}
	// The [2020, 2023) row is untouched, so its etag still works.
	if _, err := l.change(id, y2021, &addressesv1.AddressFields{PostalCode: ptr("ZZ4")}, &early, "postal_code"); err != nil {
		t.Errorf("an etag from an untouched row: %v", err)
	}

	// Retire: a stale etag is Aborted, and a fresh one succeeds.
	shaped := l.shaped()
	token := etagOf(t, l.pool, shaped, time.Now())
	if _, err := l.c.CorrectAddress(context.Background(), withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: shaped, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ9")}, UpdateMask: mask("postal_code"),
	})); err != nil {
		t.Fatal(err)
	}
	_, err = l.retire(shaped, y2025, &token)
	expectCode(t, "retire with a stale etag", err, connect.CodeAborted)
	fresh := etagOf(t, l.pool, shaped, time.Now())
	r, err := l.retire(shaped, y2025, &fresh)
	if err != nil {
		t.Fatalf("retire with a fresh etag: %v", err)
	}
	// The retired row's etag changed with it.
	_, err = l.change(shaped, y2024, &addressesv1.AddressFields{PostalCode: ptr("ZZ8")}, &fresh, "postal_code")
	expectCode(t, "an etag from the ended row", err, connect.CodeAborted)

	// A reopening change acts on no row, so any etag is rejected.
	_, err = l.change(shaped, y2026, &addressesv1.AddressFields{Locality: ptr("X")}, ptr(r.GetEtag()), "locality")
	expectCode(t, "a current etag on a reopening change", err, connect.CodeFailedPrecondition, "no existing row")
	_, err = l.change(shaped, y2026, &addressesv1.AddressFields{Locality: ptr("X")}, &fresh, "locality")
	expectCode(t, "a stale etag on a reopening change", err, connect.CodeAborted)
}

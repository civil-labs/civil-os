//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	addressesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/addresses/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for MoveAddressBoundary and RemoveAddressBoundary
// (docs/archive/address-writes/spec.md, acceptance criterion 7).

var y2022 = time.Date(2022, 1, 1, 0, 0, 0, 0, time.UTC)

func (l lifecycle) move(id string, boundary, to time.Time, etag *string) ([]*addressesv1.Address, error) {
	l.t.Helper()
	res, err := l.c.MoveAddressBoundary(context.Background(), withTrace(&addressesv1.MoveAddressBoundaryRequest{
		AddressId: id, Boundary: timestamppb.New(boundary), MoveTo: timestamppb.New(to), Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAddresses(), nil
}

func (l lifecycle) remove(id string, boundary time.Time, keep addressesv1.Keep, etag *string) (*addressesv1.Address, error) {
	l.t.Helper()
	res, err := l.c.RemoveAddressBoundary(context.Background(), withTrace(&addressesv1.RemoveAddressBoundaryRequest{
		AddressId: id, Boundary: timestamppb.New(boundary), Keep: keep, Etag: etag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetAddress(), nil
}

// referFrom2020 makes a new, non-voided party refer to address id from 2020
// with no end.
func (l lifecycle) referFrom2020(id string) string {
	l.t.Helper()
	var party string
	err := l.pool.QueryRow(context.Background(), `
		WITH p AS (
			INSERT INTO core.parties (public_id, trace_id) VALUES (gen_random_uuid(), 'test')
			RETURNING party_id, public_id
		), pa AS (
			INSERT INTO core.party_attributes (party_id, name, address_id, legal_valid_range, trace_id)
			SELECT p.party_id, 'Test Party', a.address_id, tstzrange('2020-01-01', NULL), 'test'
			FROM p, core.addresses a WHERE a.public_id = $1
		)
		SELECT public_id::text FROM p`, id).Scan(&party)
	if err != nil {
		l.t.Fatal(err)
	}
	return party
}

func TestMoveAddressBoundary(t *testing.T) {
	l := startLifecycle(t)
	id := tu.AddressID(tu.HistoricalAddress)

	before := snapshot(t, l.pool, id)
	_, err := l.move(id, y2023, y2019, nil)
	expectCode(t, "move past a boundary", err, connect.CodeFailedPrecondition, "2020")
	_, err = l.move(id, y2023, y2020, nil)
	expectCode(t, "move that empties a row", err, connect.CodeFailedPrecondition, "2020")
	_, err = l.move(id, y2021, y2022, nil)
	expectCode(t, "not a boundary", err, connect.CodeFailedPrecondition, "2020", "2023")
	_, err = l.move(id, y2023, y2023, nil)
	expectCode(t, "move_to equal to boundary", err, connect.CodeInvalidArgument)
	if snapshot(t, l.pool, id) != before {
		t.Error("a rejected move changed the address")
	}

	history := historyRows(t, l.pool, id)
	got, err := l.move(id, y2023, y2022, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("move returned %d rows, want 2", len(got))
	}
	checkBounds(t, "earlier row", got[0], &y2020, &y2022)
	checkBounds(t, "later row", got[1], &y2022, nil)
	if got[0].GetEtag() != etagOf(t, l.pool, id, y2021) || got[1].GetEtag() != etagOf(t, l.pool, id, y2024) {
		t.Error("the returned etags differ from a read's")
	}
	if got[0].GetAddressLine_1() != "5 Old Fixture Way" || got[1].GetAddressLine_1() != "5 Fixture Way" {
		t.Errorf("values moved with the boundary: %v, %v", got[0], got[1])
	}
	expectRows(t, "after moving 2023 to 2022", l.pool, id, "[2020, 2022)", "[2022, ∞)")
	if h := historyRows(t, l.pool, id); h != history+2 {
		t.Errorf("history rows %d, want %d", h, history+2)
	}
	_, err = l.move(id, y2023, y2022, nil)
	expectCode(t, "the same move again", err, connect.CodeFailedPrecondition)

	// Moving the first start later would uncover 2020, when parcel 5 refers
	// to the address.
	before = snapshot(t, l.pool, id)
	_, err = l.move(id, y2020, y2021, nil)
	expectCode(t, "uncovering a referred-to time", err, connect.CodeFailedPrecondition, tu.ParcelID(5))
	if snapshot(t, l.pool, id) != before {
		t.Error("a rejected move changed the address")
	}

	// Moving it earlier covers more time, so nothing is checked.
	got, err = l.move(id, y2020, y2019, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("moving a start with no row before it returned %d rows, want 1", len(got))
	}
	checkBounds(t, "extended back", got[0], &y2019, &y2022)
}

func TestRemoveAddressBoundary(t *testing.T) {
	l := startLifecycle(t)
	ctx := context.Background()
	id := tu.AddressID(tu.HistoricalAddress)

	before := snapshot(t, l.pool, id)
	_, err := l.remove(id, y2023, addressesv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "merge without keep", err, connect.CodeInvalidArgument)
	_, err = l.remove(id, y2020, addressesv1.Keep_KEEP_UNSPECIFIED, nil)
	expectCode(t, "remove the first start", err, connect.CodeFailedPrecondition)
	_, err = l.remove(id, y2021, addressesv1.Keep_KEEP_LATER, nil)
	expectCode(t, "not a boundary", err, connect.CodeFailedPrecondition, "2020", "2023")
	if snapshot(t, l.pool, id) != before {
		t.Error("a rejected remove changed the address")
	}

	a, err := l.remove(id, y2023, addressesv1.Keep_KEEP_LATER, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "merged", a, &y2020, nil)
	if a.GetAddressLine_1() != "5 Fixture Way" || a.Coordinates == nil {
		t.Errorf("merged row = %v, want the later row's values", a)
	}
	expectRows(t, "after removing 2023", l.pool, id, "[2020, ∞)")
	if got := readAt(t, l.pool, id, y2021); got.GetAddressLine_1() != "5 Fixture Way" {
		t.Errorf("a read at 2021 = %v, want the later values", got)
	}
	var deleted int
	if err := l.pool.QueryRow(ctx, `
		SELECT count(*) FROM core.address_attributes_history h
		JOIN core.addresses a ON a.address_id = h.address_id
		WHERE a.public_id = $1 AND h.address_line_1 = '5 Old Fixture Way'
		  AND h.legal_valid_range = tstzrange('2020-01-01', '2023-01-01')`, id).Scan(&deleted); err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Errorf("the deleted row is in history %d times, want once", deleted)
	}
	_, err = l.remove(id, y2023, addressesv1.Keep_KEEP_LATER, nil)
	expectCode(t, "the same remove again", err, connect.CodeFailedPrecondition)
}

func TestRemoveAddressBoundaryKeepEarlier(t *testing.T) {
	l := startLifecycle(t)
	id := tu.AddressID(tu.HistoricalAddress)
	a, err := l.remove(id, y2023, addressesv1.Keep_KEEP_EARLIER, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "merged", a, &y2020, nil)
	if a.GetAddressLine_1() != "5 Old Fixture Way" || a.Coordinates != nil {
		t.Errorf("merged row = %v, want the earlier row's values", a)
	}
}

// Removing a retirement makes the address open again (on a new address with
// address 5's rows, per docs/archive/address-writes/plan.md, finding 5).
func TestRemoveRetirement(t *testing.T) {
	l := startLifecycle(t)
	id := l.shaped()
	if _, err := l.retire(id, y2025, nil); err != nil {
		t.Fatal(err)
	}
	_, err := l.remove(id, y2025, addressesv1.Keep_KEEP_LATER, nil)
	expectCode(t, "keep where one row meets", err, connect.CodeInvalidArgument)

	a, err := l.remove(id, y2025, addressesv1.Keep_KEEP_UNSPECIFIED, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "unretired", a, &y2023, nil)
	if readAt(t, l.pool, id, y2026) == nil {
		t.Error("the address is still retired in 2026")
	}
}

// Boundaries at a gap: rows [2020, 2022) and [2024, ∞).
func TestAddressBoundaryGaps(t *testing.T) {
	l := startLifecycle(t)
	gapped := func() string {
		t.Helper()
		id := l.shaped() // [2020, 2023), [2023, ∞)
		if _, err := l.move(id, y2023, y2022, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := l.retire(id, y2023, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := l.remove(id, y2022, addressesv1.Keep_KEEP_EARLIER, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := l.change(id, y2024, &addressesv1.AddressFields{AddressLine_1: ptr("7 Later Way")}, nil, "address_line_1"); err != nil {
			t.Fatal(err)
		}
		expectRows(t, "gapped", l.pool, id, "[2020, 2023)", "[2024, ∞)")
		if _, err := l.move(id, y2023, y2022, nil); err != nil {
			t.Fatal(err)
		}
		expectRows(t, "gapped", l.pool, id, "[2020, 2022)", "[2024, ∞)")
		return id
	}

	// A party refers to the address from 2020, gap or not.
	id := gapped()
	party := l.referFrom2020(id)

	// Narrowing the gap uncovers nothing, so the reference isn't checked.
	got, err := l.move(id, y2024, y2023, nil)
	if err != nil {
		t.Fatalf("narrowing the gap from the later side: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("move returned %d rows, want 1", len(got))
	}
	checkBounds(t, "later row", got[0], &y2023, nil)
	// Widening it uncovers referred-to time.
	_, err = l.move(id, y2023, y2024, nil)
	expectCode(t, "widening the gap from the later side", err, connect.CodeFailedPrecondition, party)
	_, err = l.move(id, y2022, y2021, nil)
	expectCode(t, "widening the gap from the earlier side", err, connect.CodeFailedPrecondition, party)
	// A move can't pass the boundary across the gap.
	_, err = l.move(id, y2022, y2023, nil)
	expectCode(t, "closing the gap by a move", err, connect.CodeFailedPrecondition, "2023")

	// Removing the earlier row's end closes the gap forwards.
	a, err := l.remove(id, y2022, addressesv1.Keep_KEEP_UNSPECIFIED, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "extended forwards", a, &y2020, &y2023)
	expectRows(t, "gap closed forwards", l.pool, id, "[2020, 2023)", "[2023, ∞)")

	// Removing the later row's start closes it backwards.
	id = gapped()
	a, err = l.remove(id, y2024, addressesv1.Keep_KEEP_UNSPECIFIED, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkBounds(t, "extended back", a, &y2022, nil)
	if a.GetAddressLine_1() != "7 Later Way" {
		t.Errorf("extended row = %v", a)
	}
	expectRows(t, "gap closed backwards", l.pool, id, "[2020, 2022)", "[2022, ∞)")
}

func TestAddressBoundaryEtag(t *testing.T) {
	l := startLifecycle(t)
	ctx := context.Background()
	id := tu.AddressID(tu.HistoricalAddress)
	early := etagOf(t, l.pool, id, y2021)
	later := etagOf(t, l.pool, id, y2024)

	// A remove must name the kept row.
	before := snapshot(t, l.pool, id)
	_, err := l.remove(id, y2023, addressesv1.Keep_KEEP_LATER, &early)
	expectCode(t, "the dropped row's etag", err, connect.CodeFailedPrecondition)
	if snapshot(t, l.pool, id) != before {
		t.Error("a rejected remove changed the address")
	}

	// A stale etag is Aborted.
	if _, err := l.c.CorrectAddress(ctx, withTrace(&addressesv1.CorrectAddressRequest{
		AddressId: id, Fields: &addressesv1.AddressFields{PostalCode: ptr("ZZ7")}, UpdateMask: mask("postal_code"),
	})); err != nil {
		t.Fatal(err)
	}
	_, err = l.remove(id, y2023, addressesv1.Keep_KEEP_LATER, &later)
	expectCode(t, "a stale etag", err, connect.CodeAborted)

	// A move accepts either neighbour's etag.
	got, err := l.move(id, y2023, y2022, &early)
	if err != nil {
		t.Fatalf("move with the earlier row's etag: %v", err)
	}
	fresh := got[1].GetEtag()
	if _, err := l.move(id, y2022, y2021, &fresh); err != nil {
		t.Fatalf("move with the later row's etag: %v", err)
	}
	// Both rows changed, so the earlier etag is stale now.
	_, err = l.move(id, y2021, y2022, &early)
	expectCode(t, "a stale etag on a move", err, connect.CodeAborted)
}

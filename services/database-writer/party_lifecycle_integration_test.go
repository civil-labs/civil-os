//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/civil-labs/civil-os/internal/etag"
	partiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for RetireParty, VoidParty, MovePartyBoundary and
// RemovePartyBoundary (docs/archive/party-writes/spec.md, acceptance criteria 4 to
// 6, the rest of 7, and 8 through partyWriter.expect and checkLogs).

// addTransfer records, by SQL, a transfer at `at` naming party id as the
// grantee of parcel n, and returns the transfer's public ID. No API writes
// transfers yet.
func (w partyWriter) addTransfer(id string, parcel int, at time.Time) string {
	w.t.Helper()
	var transfer string
	err := w.pool.QueryRow(context.Background(), `
		WITH t AS (
			INSERT INTO core.real_property_transfers (transfer_timestamp, trace_id) VALUES ($3, 'test')
			RETURNING real_property_transfer_id, public_id)
		INSERT INTO core.real_property_transfer_party_parcels
			(real_property_transfer_id, parcel_id, party_id, is_grantor, transferred_share, trace_id)
		SELECT t.real_property_transfer_id, p.parcel_id, pt.party_id, false, 1, 'test'
		FROM t, core.parcels p, core.parties pt
		WHERE p.public_id = $2 AND pt.public_id = $1
		RETURNING (SELECT public_id::text FROM t)`, id, tu.ParcelID(parcel), at).Scan(&transfer)
	if err != nil {
		w.t.Fatal(err)
	}
	return transfer
}

// own records, by SQL, party id owning all of a record over [from, to):
// table is parcel_parties, with recordID a parcel's public ID, or
// improvement_parties, with an improvement's. No API writes ownership yet.
func (w partyWriter) own(table, recordID, id string, from time.Time, to *time.Time) {
	w.t.Helper()
	col, records := "parcel_id", "core.parcels"
	if table == "improvement_parties" {
		col, records = "improvement_id", "core.improvements"
	}
	w.exec(`
		INSERT INTO core.`+table+` (`+col+`, party_id, ownership_share, legal_valid_range, trace_id)
		SELECT r.`+col+`, pt.party_id, 1, tstzrange($3, $4, '[)'), 'test'
		FROM `+records+` r, core.parties pt
		WHERE r.public_id = $1 AND pt.public_id = $2`, recordID, id, from, to)
}

// rowsAt is how many visible attribute rows party id has at `at`: 0 when
// reads leave it out.
func (w partyWriter) rowsAt(id string, at time.Time) int {
	w.t.Helper()
	var n int
	if err := w.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM core.party_attributes pa JOIN core.parties p ON p.party_id = pa.party_id
		WHERE p.public_id = $1 AND NOT p.is_voided AND pa.legal_valid_range @> $2::timestamptz`, id, at).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestRetireParty(t *testing.T) {
	w := startPartyWriter(t)
	party1 := tu.PartyID(1)

	// Party 1 owns parcels 1 and 11 from 2020 on.
	before := w.snapshot(party1)
	_, err := w.retire(party1, y2026, nil)
	w.refused("an owner", party1, before, err, connect.CodeFailedPrecondition,
		"cannot retire party "+party1, "parcel "+tu.ParcelID(1), "parcel "+tu.ParcelID(11))

	// A party that owns nothing retires, and reads at 2026 leave it out.
	id := w.mustCreate("Fixture Owner 80", y2020)
	p, err := w.retire(id, y2026, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "retired", p, &y2020, &y2026, "Fixture Owner 80", nil)
	w.checkRows("retired", id, []partyRow{{from: &y2020, to: &y2026, name: "Fixture Owner 80", traceID: writeTraceID}})
	if w.rowsAt(id, y2026) != 0 || w.rowsAt(id, y2025) != 1 {
		t.Errorf("after retiring at 2026: %d rows at 2026, %d at 2025", w.rowsAt(id, y2026), w.rowsAt(id, y2025))
	}
	if n := w.history(id); n != 1 {
		t.Errorf("history rows = %d, want 1", n)
	}
	before = w.snapshot(id)
	_, err = w.retire(id, y2026, nil)
	w.refused("retiring again", id, before, err, connect.CodeFailedPrecondition, "already retired")

	// A party named only in a transfer in 2025 can't retire in 2024, but can
	// in 2026: the transfer is then before T.
	id = w.mustCreate("Fixture Owner 81", y2020)
	transfer := w.addTransfer(id, 1, y2025)
	before = w.snapshot(id)
	_, err = w.retire(id, y2024, nil)
	w.refused("named in a later transfer", id, before, err, connect.CodeFailedPrecondition,
		"transfer "+transfer+" on 2025-01-01T00:00:00Z")
	w.mustRetire(id, y2026)

	// A party owning only an improvement is refused, naming it.
	id = w.mustCreate("Fixture Owner 82", y2020)
	w.own("improvement_parties", tu.FixtureID(tu.ImprovementPrefix, 1), id, y2020, nil)
	before = w.snapshot(id)
	_, err = w.retire(id, y2026, nil)
	w.refused("an improvement owner", id, before, err, connect.CodeFailedPrecondition,
		"improvement "+tu.FixtureID(tu.ImprovementPrefix, 1))

	// Ownership that ends before T doesn't block: only [T, ∞) counts.
	id = w.mustCreate("Fixture Owner 83", y2020)
	w.own("parcel_parties", tu.ParcelID(3), id, y2020, &y2024)
	w.mustRetire(id, y2024)

	// Ownership of a voided parcel is ignored: parcel 20 is voided.
	id = w.mustCreate("Fixture Owner 84", y2020)
	w.own("parcel_parties", tu.ParcelID(20), id, y2020, nil)
	w.mustRetire(id, y2026)

	// The row containing T must exist, and T can't be its start.
	id = w.mustCreate("Fixture Owner 85", y2020)
	before = w.snapshot(id)
	_, err = w.retire(id, y2020, nil)
	w.refused("at the row's start", id, before, err, connect.CodeFailedPrecondition, "would be empty")
	_, err = w.retire(id, y2019, nil)
	w.refused("before the party began", id, before, err, connect.CodeFailedPrecondition, "hasn't begun")
	_, err = w.retire(tu.PartyID(8), y2021, nil)
	w.expect("with a later row", err, connect.CodeFailedPrecondition, "a later row starts at 2023-01-01T00:00:00Z")

	// Etags: the row containing T, current.
	tag := w.partyEtag(id, y2025)
	parcelTag := etag.Encode(etag.KindParcelAttributes, &y2020, time.Now())
	_, err = w.retire(id, y2026, &parcelTag)
	w.refused("a parcel etag", id, before, err, connect.CodeInvalidArgument, "etag")
	stale := etag.Encode(etag.KindPartyAttributes, &y2020, time.Now())
	_, err = w.retire(id, y2026, &stale)
	w.refused("a stale etag", id, before, err, connect.CodeAborted)
	if _, err := w.retire(id, y2026, &tag); err != nil {
		t.Errorf("retire with the current etag: %v", err)
	}
	other := w.partyEtag(tu.PartyID(8), y2021)
	_, err = w.retire(tu.PartyID(8), y2024, &other)
	w.expect("an etag of another row", err, connect.CodeFailedPrecondition, "2023-01-01T00:00:00Z")

	// A party whose only row has no start retires the same way.
	id = w.mustCreate("Fixture Owner 86", y2020)
	w.exec(`UPDATE core.party_attributes pa SET legal_valid_range = tstzrange(NULL, NULL)
		FROM core.parties p WHERE p.party_id = pa.party_id AND p.public_id = $1`, id)
	p, err = w.retire(id, y2026, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "retired, unbounded below", p, nil, &y2026, "Fixture Owner 86", nil)

	_, err = w.retire(tu.PartyID(11), y2026, nil)
	w.expect("a voided party", err, connect.CodeNotFound, tu.PartyID(11))
}

func TestVoidParty(t *testing.T) {
	w := startPartyWriter(t)
	ctx := context.Background()

	// A new party voids, and is then gone to every write.
	id := w.mustCreate("Fixture Owner 87", y2020)
	tag := w.partyEtag(id, y2021)
	if err := w.void(id, &tag); err != nil {
		t.Fatal(err)
	}
	var voided bool
	var voidedAt *time.Time
	var traceID string
	if err := w.pool.QueryRow(ctx, `SELECT is_voided, voided_at, trace_id FROM core.parties WHERE public_id = $1`, id).
		Scan(&voided, &voidedAt, &traceID); err != nil {
		t.Fatal(err)
	}
	if !voided || voidedAt == nil || traceID != writeTraceID {
		t.Errorf("voided party: is_voided %v, voided_at %v, trace_id %q", voided, voidedAt, traceID)
	}
	if w.rowsAt(id, y2021) != 0 {
		t.Error("a voided party still has a visible row")
	}
	w.checkRows("voided", id, []partyRow{{from: &y2020, name: "Fixture Owner 87"}})
	w.expect("voiding twice", w.void(id, nil), connect.CodeNotFound, id)
	_, err := w.correct(id, y2021, &partiesv1.PartyFields{Name: ptr("x")}, nil, "name")
	w.expect("correcting a voided party", err, connect.CodeNotFound, id)

	// Party 1 owns parcels 1 and 11, and is named in transfers 2, 4 and 5,
	// at any legal time. Transfer 4 is on a voided parcel, and still counts.
	party1 := tu.PartyID(1)
	before := w.snapshot(party1)
	w.refused("an owner", party1, before, w.void(party1, nil), connect.CodeFailedPrecondition,
		"cannot void party "+party1, "parcel "+tu.ParcelID(1), "parcel "+tu.ParcelID(11),
		"transfer "+tu.FixtureID(tu.TransferPrefix, 2), "transfer "+tu.FixtureID(tu.TransferPrefix, 4),
		"transfer "+tu.FixtureID(tu.TransferPrefix, 5))

	// Ownership that has ended still blocks a void.
	id = w.mustCreate("Fixture Owner 88", y2020)
	w.own("parcel_parties", tu.ParcelID(3), id, y2020, &y2021)
	before = w.snapshot(id)
	w.refused("a past owner", id, before, w.void(id, nil), connect.CodeFailedPrecondition, "parcel "+tu.ParcelID(3))

	// A party named only in a transfer is refused.
	id = w.mustCreate("Fixture Owner 89", y2020)
	transfer := w.addTransfer(id, 1, y2025)
	before = w.snapshot(id)
	w.refused("named in a transfer", id, before, w.void(id, nil), connect.CodeFailedPrecondition, "transfer "+transfer)

	// Ownership of a voided parcel is ignored.
	id = w.mustCreate("Fixture Owner 79", y2020)
	w.own("parcel_parties", tu.ParcelID(20), id, y2020, nil)
	if err := w.void(id, nil); err != nil {
		t.Errorf("voiding the owner of only a voided parcel: %v", err)
	}

	// The etag's kind is checked; its row isn't.
	id = w.mustCreate("Fixture Owner 78", y2020)
	parcelTag := etag.Encode(etag.KindParcelAttributes, &y2020, time.Now())
	w.expect("a parcel etag", w.void(id, &parcelTag), connect.CodeInvalidArgument, "etag")
	stale := etag.Encode(etag.KindPartyAttributes, &y2019, time.Now())
	if err := w.void(id, &stale); err != nil {
		t.Errorf("void with an etag of no row: %v", err)
	}

	w.expect("an already voided party", w.void(tu.PartyID(11), nil), connect.CodeNotFound, tu.PartyID(11))
	w.expect("an unknown party", w.void(tu.PartyID(99), nil), connect.CodeNotFound, tu.PartyID(99))
}

func TestMovePartyBoundary(t *testing.T) {
	w := startPartyWriter(t)
	party8 := tu.PartyID(8)
	addr8, addr18 := tu.AddressID(8), tu.AddressID(18)

	// Moving 2023 to 2022 moves both rows; address 8 covers [2022, 2023).
	tag := w.partyEtag(party8, y2024)
	moved, err := w.move(party8, y2023, y2022, &tag)
	if err != nil {
		t.Fatal(err)
	}
	if len(moved) != 2 {
		t.Fatalf("moved %d rows, want 2", len(moved))
	}
	checkParty(t, "earlier row", moved[0], &y2020, &y2022, "Fixture Owner 8 Formerly", &addr18)
	checkParty(t, "later row", moved[1], &y2022, nil, "Fixture Owner 8", &addr8)
	w.checkRows("moved", party8, []partyRow{
		{from: &y2020, to: &y2022, name: "Fixture Owner 8 Formerly", address: &addr18, traceID: writeTraceID},
		{from: &y2022, name: "Fixture Owner 8", address: &addr8, traceID: writeTraceID},
	})
	if n := w.history(party8); n != 2 {
		t.Errorf("history rows = %d, want 2", n)
	}

	// Moving its first start from 2020 to 2021 uncovers time in which it
	// owns parcels 8 and 18.
	before := w.snapshot(party8)
	_, err = w.move(party8, y2020, y2021, nil)
	w.refused("uncovering ownership", party8, before, err, connect.CodeFailedPrecondition,
		"cannot move the boundary of party "+party8, "parcel "+tu.ParcelID(8), "parcel "+tu.ParcelID(18))
	// The stale etag of the row before the move.
	_, err = w.move(party8, y2022, y2023, &tag)
	w.refused("a stale etag", party8, before, err, connect.CodeAborted)
	_, err = w.move(party8, y2021, y2022, nil)
	w.refused("no boundary there", party8, before, err, connect.CodeFailedPrecondition, "no row starts or ends")
	_, err = w.move(party8, y2022, y2019, nil)
	w.refused("passing the boundary before", party8, before, err, connect.CodeFailedPrecondition, "pass the boundary at 2020-01-01T00:00:00Z")

	// Moving a first start earlier gains time, so the row's address must
	// cover it: address 18 starts in 2020.
	_, err = w.move(party8, y2020, y2019, nil)
	w.refused("an address that doesn't cover the gain", party8, before, err, connect.CodeFailedPrecondition,
		addr18, "[2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z)")

	// Moving an end earlier uncovers [T', T): ownership ending inside it
	// blocks, and ownership ending before it doesn't.
	id := w.mustCreate("Fixture Owner 77", y2020)
	w.mustRetire(id, y2026)
	w.own("parcel_parties", tu.ParcelID(3), id, y2020, &y2025)
	before = w.snapshot(id)
	_, err = w.move(id, y2026, y2024, nil)
	w.refused("an end over ownership", id, before, err, connect.CodeFailedPrecondition, "parcel "+tu.ParcelID(3))
	moved, err = w.move(id, y2026, y2025, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "end moved", moved[0], &y2020, &y2025, "Fixture Owner 77", nil)

	_, err = w.move(tu.PartyID(11), y2020, y2021, nil)
	w.expect("a voided party", err, connect.CodeNotFound, tu.PartyID(11))
}

func TestRemovePartyBoundary(t *testing.T) {
	w := startPartyWriter(t)
	party8 := tu.PartyID(8)
	addr8 := tu.AddressID(8)

	before := w.snapshot(party8)
	_, err := w.remove(party8, y2023, partiesv1.Keep_KEEP_UNSPECIFIED, nil)
	w.refused("two rows without keep", party8, before, err, connect.CodeInvalidArgument, "keep")
	_, err = w.remove(party8, y2020, partiesv1.Keep_KEEP_UNSPECIFIED, nil)
	w.refused("the first start", party8, before, err, connect.CodeFailedPrecondition, "first start")
	wrong := w.partyEtag(party8, y2021)
	_, err = w.remove(party8, y2023, partiesv1.Keep_KEEP_LATER, &wrong)
	w.refused("the etag of the dropped row", party8, before, err, connect.CodeFailedPrecondition, "2023-01-01T00:00:00Z")

	// Keeping the later row: one row [2020, ∞) named 'Fixture Owner 8'.
	tag := w.partyEtag(party8, y2024)
	p, err := w.remove(party8, y2023, partiesv1.Keep_KEEP_LATER, &tag)
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "merged", p, &y2020, nil, "Fixture Owner 8", &addr8)
	w.checkRows("merged", party8, []partyRow{{from: &y2020, name: "Fixture Owner 8", address: &addr8, traceID: writeTraceID}})

	// Undoing a retirement: the row with an address must cover what it
	// gains. Address 2 ends in 2026.
	id := w.mustCreate("Fixture Owner 76", y2020)
	if _, err := w.change(id, y2021, &partiesv1.PartyFields{MailingAddressId: ptr(tu.AddressID(2))}, nil, "mailing_address_id"); err != nil {
		t.Fatal(err)
	}
	w.mustRetire(id, y2024)
	w.endAddressAt(2, y2026)
	before = w.snapshot(id)
	_, err = w.remove(id, y2024, partiesv1.Keep_KEEP_UNSPECIFIED, nil)
	w.refused("an address that ends", id, before, err, connect.CodeFailedPrecondition,
		tu.AddressID(2), "[2026-01-01T00:00:00Z, open)")
	_, err = w.remove(id, y2024, partiesv1.Keep_KEEP_EARLIER, nil)
	w.refused("keep with one row", id, before, err, connect.CodeInvalidArgument, "keep")

	// Without that address the retirement is undone.
	id = w.mustCreate("Fixture Owner 75", y2020)
	w.mustRetire(id, y2024)
	p, err = w.remove(id, y2024, partiesv1.Keep_KEEP_UNSPECIFIED, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "unretired", p, &y2020, nil, "Fixture Owner 75", nil)

	_, err = w.remove(tu.PartyID(11), y2023, partiesv1.Keep_KEEP_LATER, nil)
	w.expect("a voided party", err, connect.CodeNotFound, tu.PartyID(11))
}

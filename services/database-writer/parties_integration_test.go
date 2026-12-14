//go:build integration

package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	partiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"
	"github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1/partiesv1connect"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the party writes (docs/archive/party-writes/spec.md, acceptance criteria
// 1 to 3, 7 and 8; party_lifecycle_integration_test.go has 4 to 6).

// writeTraceID is the trace ID in traceparent, which every written row must
// carry.
const writeTraceID = "4bf92f3577b34da6a3ce929d0e0e4736"

// syncBuffer is a bytes.Buffer that the writer's handlers can log to from
// their own goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// partyWriter is a writer on a fresh fixture database, logging every level
// to logs.
type partyWriter struct {
	t    *testing.T
	c    partiesv1connect.PartiesWriteServiceClient
	pool *pgxpool.Pool
	logs *syncBuffer
}

func startPartyWriter(t *testing.T) partyWriter {
	t.Helper()
	pool := tu.FixtureDatabase(t).Pool(t)
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	srv := httptest.NewServer(newHandler(pool, logger))
	t.Cleanup(srv.Close)
	// After every test, the writer's log, at every level, has no name or
	// address in it (criterion 8). Cleanups run last first, so the server
	// has stopped and logged its last line.
	t.Cleanup(func() { checkLogs(t, logs.String()) })
	return partyWriter{t, partiesv1connect.NewPartiesWriteServiceClient(http.DefaultClient, srv.URL), pool, logs}
}

// checkLogs fails the test if the writer's log contains a name or an
// address, or holds no party write at all, which would mean it wasn't
// captured.
func checkLogs(t *testing.T, logs string) {
	t.Helper()
	if !strings.Contains(logs, `"msg":"received party write"`) {
		t.Errorf("the writer logged no party write; is the log captured?\n%s", logs)
	}
	for _, p := range personalData {
		if strings.Contains(logs, p) {
			t.Errorf("the writer's log contains %q:\n%s", p, logs)
		}
	}
}

func (w partyWriter) create(name, address *string, from time.Time, legacyID *string) (*partiesv1.Party, error) {
	w.t.Helper()
	res, err := w.c.CreateParty(context.Background(), withTrace(&partiesv1.CreatePartyRequest{
		Fields:        &partiesv1.PartyFields{Name: name, MailingAddressId: address},
		EffectiveFrom: timestamppb.New(from),
		LegacyId:      legacyID,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParty(), nil
}

// mustCreate creates a test party named name from `from`, with no address.
func (w partyWriter) mustCreate(name string, from time.Time) string {
	w.t.Helper()
	p, err := w.create(&name, nil, from, nil)
	if err != nil {
		w.t.Fatalf("create %s: %v", name, err)
	}
	return p.GetPartyId()
}

func (w partyWriter) correct(id string, at time.Time, f *partiesv1.PartyFields, tag *string, paths ...string) (*partiesv1.Party, error) {
	w.t.Helper()
	res, err := w.c.CorrectParty(context.Background(), withTrace(&partiesv1.CorrectPartyRequest{
		PartyId: id, Fields: f, UpdateMask: mask(paths...), LegalAsOf: timestamppb.New(at), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParty(), nil
}

func (w partyWriter) change(id string, at time.Time, f *partiesv1.PartyFields, tag *string, paths ...string) (*partiesv1.Party, error) {
	w.t.Helper()
	res, err := w.c.ChangeParty(context.Background(), withTrace(&partiesv1.ChangePartyRequest{
		PartyId: id, Fields: f, UpdateMask: mask(paths...), EffectiveFrom: timestamppb.New(at), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParty(), nil
}

// exec runs SQL that sets up a case no write can make yet.
func (w partyWriter) exec(sql string, args ...any) {
	w.t.Helper()
	if _, err := w.pool.Exec(context.Background(), sql, args...); err != nil {
		w.t.Fatal(err)
	}
}

// endAddressAt ends address n's open row at `to`, by SQL, as if it were
// retired then without its referrers being checked.
func (w partyWriter) endAddressAt(n int, to time.Time) {
	w.t.Helper()
	w.exec(`
		UPDATE core.address_attributes aa SET legal_valid_range = tstzrange(lower(aa.legal_valid_range), $2)
		FROM core.addresses a
		WHERE a.address_id = aa.address_id AND a.public_id = $1 AND upper_inf(aa.legal_valid_range)`,
		tu.AddressID(n), to)
}

func (w partyWriter) retire(id string, at time.Time, tag *string) (*partiesv1.Party, error) {
	w.t.Helper()
	res, err := w.c.RetireParty(context.Background(), withTrace(&partiesv1.RetirePartyRequest{
		PartyId: id, EffectiveTo: timestamppb.New(at), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParty(), nil
}

// mustRetire retires party id at `at`.
func (w partyWriter) mustRetire(id string, at time.Time) {
	w.t.Helper()
	if _, err := w.retire(id, at, nil); err != nil {
		w.t.Fatalf("retire %s: %v", id, err)
	}
}

func (w partyWriter) void(id string, tag *string) error {
	w.t.Helper()
	_, err := w.c.VoidParty(context.Background(), withTrace(&partiesv1.VoidPartyRequest{PartyId: id, Etag: tag}))
	return err
}

func (w partyWriter) move(id string, boundary, to time.Time, tag *string) ([]*partiesv1.Party, error) {
	w.t.Helper()
	res, err := w.c.MovePartyBoundary(context.Background(), withTrace(&partiesv1.MovePartyBoundaryRequest{
		PartyId: id, Boundary: timestamppb.New(boundary), MoveTo: timestamppb.New(to), Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParties(), nil
}

func (w partyWriter) remove(id string, boundary time.Time, keep partiesv1.Keep, tag *string) (*partiesv1.Party, error) {
	w.t.Helper()
	res, err := w.c.RemovePartyBoundary(context.Background(), withTrace(&partiesv1.RemovePartyBoundaryRequest{
		PartyId: id, Boundary: timestamppb.New(boundary), Keep: keep, Etag: tag,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg.GetParty(), nil
}

// partyRow is one attribute row as stored.
type partyRow struct {
	from, to *time.Time
	name     string
	address  *string // the address's public ID
	traceID  string
}

func (r partyRow) String() string {
	addr := "none"
	if r.address != nil {
		addr = *r.address
	}
	return fmt.Sprintf("[%s, %s) %q address %s trace %s", describeStart(r.from), describeEnd(r.to), r.name, addr, r.traceID)
}

func (w partyWriter) rows(id string) []partyRow {
	w.t.Helper()
	rows, err := w.pool.Query(context.Background(), `
		SELECT lower(pa.legal_valid_range), upper(pa.legal_valid_range), pa.name, a.public_id::text, pa.trace_id
		FROM core.party_attributes pa
		JOIN core.parties p ON p.party_id = pa.party_id
		LEFT JOIN core.addresses a ON a.address_id = pa.address_id
		WHERE p.public_id = $1
		ORDER BY lower(pa.legal_valid_range) NULLS FIRST`, id)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []partyRow
	for rows.Next() {
		var r partyRow
		if err := rows.Scan(&r.from, &r.to, &r.name, &r.address, &r.traceID); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

// history is the number of party_attributes_history rows for party id.
func (w partyWriter) history(id string) int {
	w.t.Helper()
	var n int
	if err := w.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM core.party_attributes_history h
		JOIN core.parties p ON p.party_id = h.party_id WHERE p.public_id = $1`, id).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// snapshot is every attribute row of party id, with its system version, and
// its history count, so a test can check that a refused write changed
// nothing.
func (w partyWriter) snapshot(id string) string {
	w.t.Helper()
	var rows string
	err := w.pool.QueryRow(context.Background(), `
		SELECT coalesce(string_agg(pa::text, E'\n' ORDER BY lower(pa.legal_valid_range) NULLS FIRST), '')
		FROM core.parties p
		LEFT JOIN core.party_attributes pa ON pa.party_id = p.party_id
		WHERE p.public_id = $1`, id).Scan(&rows)
	if err != nil {
		w.t.Fatal(err)
	}
	return fmt.Sprintf("%s\nhistory %d", rows, w.history(id))
}

// personalData is text that only a fixture party's name or address
// contains. No error message or log line may contain it
// (docs/archive/party-writes/spec.md, Decisions: Personal data).
var personalData = []string{"Fixture Owner", "Fixture Way"}

// expect is expectCode, and checks that the error doesn't contain a name or
// an address (criterion 8).
func (w partyWriter) expect(label string, err error, want connect.Code, mentions ...string) {
	w.t.Helper()
	expectCode(w.t, label, err, want, mentions...)
	if err == nil {
		return
	}
	for _, p := range personalData {
		if strings.Contains(err.Error(), p) {
			w.t.Errorf("%s: error %q contains %q", label, err, p)
		}
	}
}

// refused checks that a write failed with want, mentioning each of
// mentions, and left party id's rows as they were in before.
func (w partyWriter) refused(label, id, before string, err error, want connect.Code, mentions ...string) {
	w.t.Helper()
	w.expect(label, err, want, mentions...)
	if id != "" {
		if after := w.snapshot(id); after != before {
			w.t.Errorf("%s: the refused write changed party %s:\nbefore %s\nafter  %s", label, id, before, after)
		}
	}
}

// checkRows compares a party's stored rows with want. A row in want with no
// traceID isn't checked for one.
func (w partyWriter) checkRows(label, id string, want []partyRow) {
	w.t.Helper()
	got := w.rows(id)
	if len(got) != len(want) {
		w.t.Errorf("%s: %d rows, want %d:\n%v", label, len(got), len(want), got)
		return
	}
	for i := range want {
		g, x := got[i], want[i]
		if !sameTime(g.from, x.from) || !sameTime(g.to, x.to) || g.name != x.name ||
			(g.address == nil) != (x.address == nil) || (g.address != nil && *g.address != *x.address) ||
			(x.traceID != "" && g.traceID != x.traceID) {
			w.t.Errorf("%s: row %d is %v, want %v", label, i, g, x)
		}
	}
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// checkParty checks a returned party's bounds, name and address, and that its
// etag is a party etag naming the row starting at from.
func checkParty(t *testing.T, label string, p *partiesv1.Party, from, to *time.Time, name string, address *string) {
	t.Helper()
	if p == nil {
		t.Fatalf("%s: no party returned", label)
	}
	if !timeEq(p.LegalValidFrom, from) || !timeEq(p.LegalValidTo, to) {
		t.Errorf("%s: bounds [%v, %v), want [%v, %v)", label, p.LegalValidFrom, p.LegalValidTo, from, to)
	}
	if p.GetName() != name {
		t.Errorf("%s: name %q, want %q", label, p.GetName(), name)
	}
	if (p.MailingAddressId == nil) != (address == nil) || (address != nil && p.GetMailingAddressId() != *address) {
		t.Errorf("%s: mailing_address_id %v, want %v", label, p.MailingAddressId, address)
	}
	if (p.MailingAddress == nil) != (p.MailingAddressId == nil) {
		t.Errorf("%s: mailing_address %v with mailing_address_id %v", label, p.MailingAddress, p.MailingAddressId)
	}
	got, _, err := etag.Decode(etag.KindPartyAttributes, p.GetEtag())
	if err != nil {
		t.Fatalf("%s: etag %q: %v", label, p.GetEtag(), err)
	}
	if !sameTime(got, from) {
		t.Errorf("%s: etag names the row starting %v, want %v", label, got, from)
	}
}

// partyEtag returns the etag a read at legal time at would give party id.
func (w partyWriter) partyEtag(id string, at time.Time) string {
	w.t.Helper()
	var from *time.Time
	var version time.Time
	err := w.pool.QueryRow(context.Background(), `
		SELECT lower(pa.legal_valid_range), pa.system_updated_at
		FROM core.party_attributes pa JOIN core.parties p ON p.party_id = pa.party_id
		WHERE p.public_id = $1 AND pa.legal_valid_range @> $2::timestamptz`, id, at).Scan(&from, &version)
	if err != nil {
		w.t.Fatal(err)
	}
	return etag.Encode(etag.KindPartyAttributes, from, version)
}

func TestCreateParty(t *testing.T) {
	w := startPartyWriter(t)
	ctx := context.Background()
	addr21 := tu.AddressID(21)

	// A name is stored trimmed, with the address and a legacy_id.
	p, err := w.create(ptr("  Fixture Owner 90 \t"), &addr21, y2021, ptr("FX-PARTY-90"))
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "created", p, &y2021, nil, "Fixture Owner 90", &addr21)
	if p.GetMailingAddress() != "21 Fixture Way, Testville ZZ000" {
		t.Errorf("mailing_address = %q", p.GetMailingAddress())
	}
	w.checkRows("created", p.GetPartyId(), []partyRow{{from: &y2021, name: "Fixture Owner 90", address: &addr21, traceID: writeTraceID}})
	var legacyID, identityTrace string
	var voided bool
	if err := w.pool.QueryRow(ctx, `SELECT legacy_id, trace_id, is_voided FROM core.parties WHERE public_id = $1`,
		p.GetPartyId()).Scan(&legacyID, &identityTrace, &voided); err != nil {
		t.Fatal(err)
	}
	if legacyID != "FX-PARTY-90" || identityTrace != writeTraceID || voided {
		t.Errorf("identity row: legacy_id %q, trace_id %q, voided %v", legacyID, identityTrace, voided)
	}
	if n := w.history(p.GetPartyId()); n != 0 {
		t.Errorf("a create wrote %d history rows, want 0", n)
	}

	// Without an address, the row's address is null and the party has none.
	p, err = w.create(ptr("Fixture Owner 91"), nil, y2021, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "created without an address", p, &y2021, nil, "Fixture Owner 91", nil)
	w.checkRows("created without an address", p.GetPartyId(), []partyRow{{from: &y2021, name: "Fixture Owner 91", traceID: writeTraceID}})

	count := func() int {
		t.Helper()
		var n int
		if err := w.pool.QueryRow(ctx, `SELECT count(*) FROM core.parties`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	parties := count()

	_, err = w.create(ptr(" \t "), nil, y2021, nil)
	w.expect("a name of spaces", err, connect.CodeInvalidArgument, "name")
	_, err = w.create(nil, nil, y2021, nil)
	w.expect("no name", err, connect.CodeInvalidArgument, "name")
	_, err = w.create(ptr("Fixture Owner 92"), nil, y2021, ptr("FX-PARTY-90"))
	w.expect("a repeated legacy_id", err, connect.CodeAlreadyExists, "legacy_id")
	// Address 5's rows start in 2020.
	_, err = w.create(ptr("Fixture Owner 92"), ptr(tu.AddressID(5)), y2019, nil)
	w.expect("an address that starts later", err, connect.CodeFailedPrecondition,
		tu.AddressID(5), "[2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z)")
	_, err = w.create(ptr("Fixture Owner 92"), ptr(tu.AddressID(99)), y2021, nil)
	w.expect("an unknown address", err, connect.CodeInvalidArgument, "mailing_address_id", tu.AddressID(99))
	w.exec(`UPDATE core.addresses SET is_voided = true, voided_at = now() WHERE public_id = $1`, tu.AddressID(20))
	_, err = w.create(ptr("Fixture Owner 92"), ptr(tu.AddressID(20)), y2021, nil)
	w.expect("a voided address", err, connect.CodeInvalidArgument, "mailing_address_id", tu.AddressID(20))
	_, err = w.c.CreateParty(ctx, withTrace(&partiesv1.CreatePartyRequest{Fields: &partiesv1.PartyFields{Name: ptr("Fixture Owner 92")}}))
	w.expect("no effective_from", err, connect.CodeInvalidArgument, "effective_from")
	if n := count(); n != parties {
		t.Errorf("refused creates left %d parties, want %d", n, parties)
	}
}

func TestCorrectParty(t *testing.T) {
	w := startPartyWriter(t)
	party8 := tu.PartyID(8)
	addr8, addr18 := tu.AddressID(8), tu.AddressID(18)

	// Only the masked field of [2020, 2023) changes, and the name is trimmed.
	p, err := w.correct(party8, y2021, &partiesv1.PartyFields{Name: ptr(" Fixture Owner 8 Formerly Corrected "), MailingAddressId: ptr(tu.AddressID(1))}, nil, "name")
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "corrected name", p, &y2020, &y2023, "Fixture Owner 8 Formerly Corrected", &addr18)
	w.checkRows("corrected name", party8, []partyRow{
		{from: &y2020, to: &y2023, name: "Fixture Owner 8 Formerly Corrected", address: &addr18, traceID: writeTraceID},
		{from: &y2023, name: "Fixture Owner 8", address: &addr8, traceID: "fixture"},
	})
	if n := w.history(party8); n != 1 {
		t.Errorf("history rows = %d, want 1", n)
	}

	// Masking the address without a value clears it.
	p, err = w.correct(party8, y2021, nil, nil, "mailing_address_id")
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "cleared address", p, &y2020, &y2023, "Fixture Owner 8 Formerly Corrected", nil)
	w.checkRows("cleared address", party8, []partyRow{
		{from: &y2020, to: &y2023, name: "Fixture Owner 8 Formerly Corrected", traceID: writeTraceID},
		{from: &y2023, name: "Fixture Owner 8", address: &addr8},
	})

	// Setting an address checks it over the whole row: address 5 starts in
	// 2020, as the row does.
	addr5 := tu.AddressID(5)
	p, err = w.correct(party8, y2021, &partiesv1.PartyFields{MailingAddressId: &addr5}, nil, "mailing_address_id")
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "set address", p, &y2020, &y2023, "Fixture Owner 8 Formerly Corrected", &addr5)

	before := w.snapshot(party8)
	_, err = w.correct(party8, y2021, &partiesv1.PartyFields{}, nil, "name")
	w.refused("name masked without a value", party8, before, err, connect.CodeInvalidArgument, "name")
	_, err = w.correct(party8, y2021, &partiesv1.PartyFields{Name: ptr("   ")}, nil, "name")
	w.refused("a name of spaces", party8, before, err, connect.CodeInvalidArgument, "name")
	_, err = w.correct(party8, y2021, &partiesv1.PartyFields{Name: ptr("x")}, nil, "legacy_id")
	w.refused("an unknown path", party8, before, err, connect.CodeInvalidArgument, "legacy_id")
	_, err = w.correct(party8, y2021, &partiesv1.PartyFields{Name: ptr("x")}, nil)
	w.refused("an empty mask", party8, before, err, connect.CodeInvalidArgument, "update_mask")
	_, err = w.correct(party8, y2021, &partiesv1.PartyFields{MailingAddressId: ptr(tu.AddressID(99))}, nil, "mailing_address_id")
	w.refused("an unknown address", party8, before, err, connect.CodeInvalidArgument, tu.AddressID(99))
	w.exec(`UPDATE core.addresses SET is_voided = true, voided_at = now() WHERE public_id = $1`, tu.AddressID(20))
	_, err = w.correct(party8, y2021, &partiesv1.PartyFields{MailingAddressId: ptr(tu.AddressID(20))}, nil, "mailing_address_id")
	w.refused("a voided address", party8, before, err, connect.CodeInvalidArgument, tu.AddressID(20))
	_, err = w.correct(party8, y2019, &partiesv1.PartyFields{Name: ptr("x")}, nil, "name")
	w.refused("no row at legal_as_of", party8, before, err, connect.CodeFailedPrecondition, "2019-01-01T00:00:00Z")
	_, err = w.correct(tu.PartyID(11), y2021, &partiesv1.PartyFields{Name: ptr("x")}, nil, "name")
	w.expect("a voided party", err, connect.CodeNotFound, tu.PartyID(11))
	_, err = w.correct(tu.PartyID(99), y2021, &partiesv1.PartyFields{Name: ptr("x")}, nil, "name")
	w.expect("an unknown party", err, connect.CodeNotFound, tu.PartyID(99))

	// Address 2 ends in 2024. Party 2, which refers to it from 2020 on, can
	// still have its name corrected: the address isn't written, so it isn't
	// checked. Setting it on party 3's open row is refused.
	w.endAddressAt(2, y2024)
	party2, party3 := tu.PartyID(2), tu.PartyID(3)
	if _, err := w.correct(party2, y2025, &partiesv1.PartyFields{Name: ptr("Fixture Owner 2 Corrected")}, nil, "name"); err != nil {
		t.Errorf("correcting the name of a party whose address ended: %v", err)
	}
	before = w.snapshot(party3)
	_, err = w.correct(party3, y2021, &partiesv1.PartyFields{MailingAddressId: ptr(tu.AddressID(2))}, nil, "mailing_address_id")
	w.refused("an address that ends", party3, before, err, connect.CodeFailedPrecondition,
		tu.AddressID(2), "[2024-01-01T00:00:00Z, open)")
}

func TestChangeParty(t *testing.T) {
	w := startPartyWriter(t)
	party8 := tu.PartyID(8)
	addr8, addr18, addr21 := tu.AddressID(8), tu.AddressID(18), tu.AddressID(21)

	// A change at 2024 splits [2023, ∞), copying the unmasked name.
	p, err := w.change(party8, y2024, &partiesv1.PartyFields{MailingAddressId: &addr21, Name: ptr("ignored")}, nil, "mailing_address_id")
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "changed", p, &y2024, nil, "Fixture Owner 8", &addr21)
	w.checkRows("changed", party8, []partyRow{
		{from: &y2020, to: &y2023, name: "Fixture Owner 8 Formerly", address: &addr18, traceID: "fixture"},
		{from: &y2023, to: &y2024, name: "Fixture Owner 8", address: &addr8, traceID: writeTraceID},
		{from: &y2024, name: "Fixture Owner 8", address: &addr21, traceID: writeTraceID},
	})
	if n := w.history(party8); n != 1 {
		t.Errorf("history rows = %d, want 1 (the shrunk row)", n)
	}

	// A change of the name copies the address.
	p, err = w.change(party8, y2025, &partiesv1.PartyFields{Name: ptr("Fixture Owner 8 Renamed ")}, nil, "name")
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "renamed", p, &y2025, nil, "Fixture Owner 8 Renamed", &addr21)

	before := w.snapshot(party8)
	_, err = w.change(party8, y2023, &partiesv1.PartyFields{Name: ptr("x")}, nil, "name")
	w.refused("a change at a row's start", party8, before, err, connect.CodeFailedPrecondition, "CorrectParty")
	_, err = w.change(party8, y2026, &partiesv1.PartyFields{}, nil, "name")
	w.refused("name masked without a value", party8, before, err, connect.CodeInvalidArgument, "name")
	w.endAddressAt(2, y2026)
	_, err = w.change(party8, y2026.AddDate(0, -6, 0), &partiesv1.PartyFields{MailingAddressId: ptr(tu.AddressID(2))}, nil, "mailing_address_id")
	w.refused("an address that ends", party8, before, err, connect.CodeFailedPrecondition, tu.AddressID(2), "[2026-01-01T00:00:00Z, open)")
	_, err = w.c.ChangeParty(context.Background(), withTrace(&partiesv1.ChangePartyRequest{
		PartyId: party8, Fields: &partiesv1.PartyFields{Name: ptr("x")}, UpdateMask: mask("name"),
	}))
	w.refused("no effective_from", party8, before, err, connect.CodeInvalidArgument, "effective_from")

	// A party retired in 2022 reopens in 2023. Without name in the mask
	// that's refused, since nothing is copied.
	id := w.mustCreate("Fixture Owner 93", y2020)
	w.mustRetire(id, y2022)
	before = w.snapshot(id)
	_, err = w.change(id, y2023, &partiesv1.PartyFields{MailingAddressId: &addr21}, nil, "mailing_address_id")
	w.refused("a reopening change without name", id, before, err, connect.CodeInvalidArgument, "name")
	p, err = w.change(id, y2023, &partiesv1.PartyFields{Name: ptr("Fixture Owner 93 Reopened")}, nil, "name")
	if err != nil {
		t.Fatal(err)
	}
	checkParty(t, "reopened", p, &y2023, nil, "Fixture Owner 93 Reopened", nil)
	w.checkRows("reopened", id, []partyRow{
		{from: &y2020, to: &y2022, name: "Fixture Owner 93"},
		{from: &y2023, name: "Fixture Owner 93 Reopened", traceID: writeTraceID},
	})

	// A change before the first row reopens up to it, and the address must
	// cover the new row: address 5 starts in 2020.
	id = w.mustCreate("Fixture Owner 94", y2022)
	before = w.snapshot(id)
	_, err = w.change(id, y2019, &partiesv1.PartyFields{Name: ptr("Fixture Owner 94 Earlier"), MailingAddressId: ptr(tu.AddressID(5))}, nil, "name", "mailing_address_id")
	w.refused("a reopening address that starts later", id, before, err, connect.CodeFailedPrecondition,
		tu.AddressID(5), "[2019-01-01T00:00:00Z, 2020-01-01T00:00:00Z)")
	p, err = w.change(id, y2021, &partiesv1.PartyFields{Name: ptr("Fixture Owner 94 Earlier"), MailingAddressId: ptr(tu.AddressID(5))}, nil, "name", "mailing_address_id")
	if err != nil {
		t.Fatal(err)
	}
	addr5 := tu.AddressID(5)
	checkParty(t, "reopened before", p, &y2021, &y2022, "Fixture Owner 94 Earlier", &addr5)

	_, err = w.change(tu.PartyID(11), y2024, &partiesv1.PartyFields{Name: ptr("x")}, nil, "name")
	w.expect("a voided party", err, connect.CodeNotFound, tu.PartyID(11))
}

// TestPartyEtags covers criterion 7 for CorrectParty and ChangeParty.
func TestPartyEtags(t *testing.T) {
	w := startPartyWriter(t)
	party8 := tu.PartyID(8)
	name := &partiesv1.PartyFields{Name: ptr("Fixture Owner 8 Etag")}

	before := w.snapshot(party8)
	parcelTag := etag.Encode(etag.KindParcelAttributes, &y2020, time.Now())
	_, err := w.correct(party8, y2021, name, &parcelTag, "name")
	w.refused("a parcel etag", party8, before, err, connect.CodeInvalidArgument, "etag")
	_, err = w.correct(party8, y2021, name, ptr("not-an-etag"), "name")
	w.refused("a malformed etag", party8, before, err, connect.CodeInvalidArgument, "etag")

	// The current etag of the row written passes, and the response's etag is
	// the new one.
	tag := w.partyEtag(party8, y2021)
	p, err := w.correct(party8, y2021, name, &tag, "name")
	if err != nil {
		t.Fatal(err)
	}
	if p.GetEtag() == tag || p.GetEtag() != w.partyEtag(party8, y2021) {
		t.Errorf("returned etag %q; old %q, current %q", p.GetEtag(), tag, w.partyEtag(party8, y2021))
	}

	// The old token is stale.
	before = w.snapshot(party8)
	_, err = w.correct(party8, y2021, name, &tag, "name")
	w.refused("a stale etag", party8, before, err, connect.CodeAborted, "2020-01-01T00:00:00Z")
	// A token naming a row that's gone.
	gone := etag.Encode(etag.KindPartyAttributes, &y2019, time.Now())
	_, err = w.change(party8, y2024, name, &gone, "name")
	w.refused("an etag of a row that's gone", party8, before, err, connect.CodeAborted, "2019-01-01T00:00:00Z")
	// A current token for another row.
	other := w.partyEtag(party8, y2021)
	_, err = w.change(party8, y2024, name, &other, "name")
	w.refused("an etag of another row", party8, before, err, connect.CodeFailedPrecondition, "2023-01-01T00:00:00Z")

	// A reopening change acts on no row, so it takes no etag.
	id := w.mustCreate("Fixture Owner 95", y2020)
	w.mustRetire(id, y2022)
	tag = w.partyEtag(id, y2021)
	before = w.snapshot(id)
	_, err = w.change(id, y2023, &partiesv1.PartyFields{Name: ptr("Fixture Owner 95")}, &tag, "name")
	w.refused("an etag on a reopening change", id, before, err, connect.CodeFailedPrecondition, "send no etag")

	// The current etag of the row a change splits passes.
	tag = w.partyEtag(party8, y2024)
	if _, err := w.change(party8, y2024, name, &tag, "name"); err != nil {
		t.Errorf("a change with the current etag: %v", err)
	}
}

// TestPartyWriteTraceIDs checks that a write without a traceparent still
// stamps its rows with one trace ID.
func TestPartyWriteTraceIDs(t *testing.T) {
	w := startPartyWriter(t)
	res, err := w.c.CreateParty(context.Background(), connect.NewRequest(&partiesv1.CreatePartyRequest{
		Fields: &partiesv1.PartyFields{Name: ptr("Fixture Owner 96")}, EffectiveFrom: timestamppb.New(y2021),
	}))
	if err != nil {
		t.Fatal(err)
	}
	rows := w.rows(res.Msg.GetParty().GetPartyId())
	var identity string
	if err := w.pool.QueryRow(context.Background(), `SELECT trace_id FROM core.parties WHERE public_id = $1`,
		res.Msg.GetParty().GetPartyId()).Scan(&identity); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || len(identity) != 32 || rows[0].traceID != identity || strings.Trim(identity, "0123456789abcdef") != "" {
		t.Errorf("trace IDs: identity %q, rows %v", identity, rows)
	}
}

// TestPartyWriteFailureLogs checks the one path that logs a database error,
// an unexpected failure, for names (criterion 8; docs/archive/party-writes/plan.md,
// finding 7). Postgres refuses a NUL in text, which nothing maps to a code,
// so the write is Internal and its error is logged.
func TestPartyWriteFailureLogs(t *testing.T) {
	w := startPartyWriter(t)
	_, err := w.create(ptr("Fixture Owner 97\x00"), ptr(tu.AddressID(21)), y2021, nil)
	w.expect("a name Postgres refuses", err, connect.CodeInternal)
	logs := w.logs.String()
	if !strings.Contains(logs, `"msg":"party write failed"`) || !strings.Contains(logs, "SQLSTATE") {
		t.Errorf("the failure wasn't logged with its SQLSTATE:\n%s", logs)
	}
	// checkLogs, at cleanup, finds no name in that line.
}

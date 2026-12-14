//go:build integration

package main

import (
	"context"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgxpool"

	partiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"

	"github.com/civil-labs/civil-os/internal/etag"
	tu "github.com/civil-labs/civil-os/internal/testutil"
)

// Tests for the legal bounds and etag on party reads, and for parties with
// no mailing address (docs/archive/party-writes/spec.md, acceptance criterion 9).

// partyVersion reads the system_updated_at of party n's attribute row
// starting at from (nil: unbounded below).
func partyVersion(t *testing.T, pool *pgxpool.Pool, n int, from *time.Time) time.Time {
	t.Helper()
	var v time.Time
	err := pool.QueryRow(context.Background(), `
		SELECT pa.system_updated_at
		FROM core.party_attributes pa JOIN core.parties pt USING (party_id)
		WHERE pt.public_id = $1 AND lower(pa.legal_valid_range) IS NOT DISTINCT FROM $2`,
		tu.PartyID(n), from).Scan(&v)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// checkPartyRow checks a party's bounds, and that its etag names the row
// starting at from with version.
func checkPartyRow(t *testing.T, label string, p *partiesv1.Party, from, to *time.Time, version time.Time) {
	t.Helper()
	if p == nil {
		t.Fatalf("%s: party missing", label)
	}
	switch {
	case from == nil && p.LegalValidFrom != nil:
		t.Errorf("%s: legal_valid_from = %v, want unset", label, p.LegalValidFrom.AsTime())
	case from != nil && (p.LegalValidFrom == nil || !p.LegalValidFrom.AsTime().Equal(*from)):
		t.Errorf("%s: legal_valid_from = %v, want %v", label, p.LegalValidFrom, *from)
	}
	switch {
	case to == nil && p.LegalValidTo != nil:
		t.Errorf("%s: legal_valid_to = %v, want unset", label, p.LegalValidTo.AsTime())
	case to != nil && (p.LegalValidTo == nil || !p.LegalValidTo.AsTime().Equal(*to)):
		t.Errorf("%s: legal_valid_to = %v, want %v", label, p.LegalValidTo, *to)
	}
	gotFrom, gotVersion, err := etag.Decode(etag.KindPartyAttributes, p.GetEtag())
	if err != nil {
		t.Fatalf("%s: etag %q: %v", label, p.GetEtag(), err)
	}
	if (gotFrom == nil) != (from == nil) || (from != nil && !gotFrom.Equal(*from)) {
		t.Errorf("%s: etag names the row starting %v, want %v", label, gotFrom, from)
	}
	if !gotVersion.Equal(version) {
		t.Errorf("%s: etag version %v, want %v", label, gotVersion, version)
	}
}

func TestPartyBoundsAndEtags(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	r := startReaderOn(t, pool)
	n := tu.HistoricalParty
	id := tu.PartyID(n)
	change := tu.HistoryChange

	now := partiesByID(t, r, nil, id)[id]
	checkPartyRow(t, "party 8 now", now, &change, nil, partyVersion(t, pool, n, &change))
	early := partiesByID(t, r, at(beforeHistory), id)[id]
	checkPartyRow(t, "party 8 at 2022", early, &fixtureStart, &change, partyVersion(t, pool, n, &fixtureStart))
	if now.GetEtag() == early.GetEtag() {
		t.Errorf("both rows have etag %q", now.GetEtag())
	}

	// The reverse lookup returns the same bounds and etag.
	var byAddress *partiesv1.Party
	for _, p := range partiesAtAddressFull(t, r, n) {
		if p.GetPartyId() == id {
			byAddress = p
		}
	}
	if byAddress.GetEtag() != now.GetEtag() {
		t.Errorf("GetPartiesByAddressId etag %q, GetPartiesById %q", byAddress.GetEtag(), now.GetEtag())
	}
	checkPartyRow(t, "party 8 by address", byAddress, &change, nil, partyVersion(t, pool, n, &change))

	// An update to the current row changes its etag, through the history
	// trigger, and leaves the earlier row's alone.
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.party_attributes pa SET name = 'Fixture Owner 8 Renamed'
		FROM core.parties pt
		WHERE pt.party_id = pa.party_id AND pt.public_id = $1 AND lower(pa.legal_valid_range) = $2`,
		id, change); err != nil {
		t.Fatal(err)
	}
	after := partiesByID(t, r, nil, id)[id]
	if after.GetEtag() == now.GetEtag() {
		t.Errorf("current etag unchanged by an update: %q", after.GetEtag())
	}
	checkPartyRow(t, "party 8 now, updated", after, &change, nil, partyVersion(t, pool, n, &change))
	if got := partiesByID(t, r, at(beforeHistory), id)[id].GetEtag(); got != early.GetEtag() {
		t.Errorf("2022 etag changed from %q to %q by an update to the current row", early.GetEtag(), got)
	}
}

// A row unbounded below has no legal_valid_from, and its etag says so.
func TestPartyUnboundedStart(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	n := 4
	id := tu.PartyID(n)
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.party_attributes pa SET legal_valid_range = tstzrange(NULL, NULL)
		FROM core.parties pt
		WHERE pt.party_id = pa.party_id AND pt.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	r := startReaderOn(t, pool)

	p := partiesByID(t, r, at(time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)), id)[id]
	checkPartyRow(t, "party 4 unbounded", p, nil, nil, partyVersion(t, pool, n, nil))
}

// A party with no mailing address is still read, and still an owner and a
// transfer party everywhere, with no address (docs/archive/party-writes/plan.md,
// finding 1). Party 3 owns parcel 3 alone, half of parcel 2, improvements 2
// and 3, and is in transfers 2 and 7.
func TestPartyWithoutMailingAddress(t *testing.T) {
	pool := tu.FixtureDatabase(t).Pool(t)
	n := 3
	id := tu.PartyID(n)
	if _, err := pool.Exec(context.Background(), `
		UPDATE core.party_attributes pa SET address_id = NULL
		FROM core.parties pt
		WHERE pt.party_id = pa.party_id AND pt.public_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	r := startReaderOn(t, pool)

	p := partiesByID(t, r, nil, id)[id]
	if p.GetName() != "Fixture Owner 3" || p.MailingAddressId != nil || p.MailingAddress != nil {
		t.Errorf("party 3 = %v, want its name and no mailing address", p)
	}
	checkPartyRow(t, "party 3", p, &fixtureStart, nil, partyVersion(t, pool, n, &fixtureStart))

	if got := partiesAtAddress(t, r, n, nil); len(got) != 0 {
		t.Errorf("parties at address 3 = %v, want none", got)
	}

	d := parcelDetails(t, r, nil, 3)[tu.ParcelID(3)]
	if d.GetPrimaryOwnerName() != "Fixture Owner 3" || d.PrimaryOwnerAddress != nil {
		t.Errorf("parcel 3 owner %v at %v, want party 3's name and no address", d.PrimaryOwnerName, d.PrimaryOwnerAddress)
	}

	imps := improvementsByID(t, r, nil, nil, improvementID(2), improvementID(3))
	for _, i := range []int{2, 3} {
		var owners []string
		for _, s := range imps[improvementID(i)].GetParties() {
			owners = append(owners, s.GetPartyId())
		}
		if !slices.Contains(owners, id) {
			t.Errorf("improvement %d owners = %v, want party 3 among them", i, owners)
		}
	}

	for _, tr := range transfersByID(t, r, 2, 7) {
		found := false
		for _, tp := range tr.GetParties() {
			if tp.GetPartyId() != id {
				continue
			}
			found = true
			if tp.GetName() != "Fixture Owner 3" || tp.MailingAddress != nil {
				t.Errorf("transfer %s party 3 = %v, want its name and no mailing address", tr.GetTransferId(), tp)
			}
		}
		if !found {
			t.Errorf("transfer %s parties = %v, want party 3", tr.GetTransferId(), partyIDs(tr))
		}
	}
}

// partiesAtAddressFull is partiesAtAddress with the whole Party.
func partiesAtAddressFull(t *testing.T, r readerClients, n int) []*partiesv1.Party {
	t.Helper()
	res, err := r.parties.GetPartiesByAddressId(context.Background(), connect.NewRequest(&partiesv1.GetPartiesByAddressIdRequest{
		AddressId: tu.AddressID(n),
	}))
	if err != nil {
		t.Fatal(err)
	}
	return res.Msg.GetParties()
}

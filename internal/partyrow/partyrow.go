// Package partyrow reads one party as of one legal row, with its legal bounds
// and etag (docs/archive/party-writes/spec.md). The database reader uses it for reads
// and the database writer to return the row it wrote, so a write returns
// exactly what a read would.
package partyrow

import (
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	partiesv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parties/v1"
)

// Columns selects one party row for Scan. The query must name the identity
// row pt (core.parties) and add Joins, which gives the attribute row pa at
// the legal time $1 and the mailing address ma and maa. The address is set
// only when it is visible at $1: not voided, with a record then
// (docs/archive/address-party-read-api/spec.md, rules 1-2). A party with no
// mailing address has none (docs/archive/party-writes/spec.md, Reads).
const Columns = `pt.public_id::text, pa.name,
		CASE WHEN maa.address_id IS NOT NULL THEN ma.public_id::text END, maa.formatted_address,
		lower(pa.legal_valid_range), upper(pa.legal_valid_range), pa.system_updated_at`

// Joins joins pt to its attribute row at $1 and that row's mailing address.
const Joins = `
	JOIN core.party_attributes pa ON pa.party_id = pt.party_id AND pa.legal_valid_range @> $1::timestamptz
	LEFT JOIN core.addresses ma ON ma.address_id = pa.address_id AND NOT ma.is_voided
	LEFT JOIN core.address_attributes maa ON maa.address_id = ma.address_id AND maa.legal_valid_range @> $1::timestamptz`

// Scan builds a Party from a row selected with Columns.
func Scan(row pgx.Row) (*partiesv1.Party, error) {
	p := &partiesv1.Party{}
	var legalFrom, legalTo *time.Time
	var version time.Time
	if err := row.Scan(&p.PartyId, &p.Name, &p.MailingAddressId, &p.MailingAddress,
		&legalFrom, &legalTo, &version); err != nil {
		return nil, err
	}
	if legalFrom != nil {
		p.LegalValidFrom = timestamppb.New(*legalFrom)
	}
	if legalTo != nil {
		p.LegalValidTo = timestamppb.New(*legalTo)
	}
	p.Etag = etag.Encode(etag.KindPartyAttributes, legalFrom, version)
	return p, nil
}

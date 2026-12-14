package main

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
)

// partyBlockers names up to maxBlockers+1 records whose ownership or
// transfer rows depend on party partyID in u (docs/archive/party-writes/spec.md,
// Ownership in uncovered time): a parcel or improvement, not voided, whose
// ownership row naming the party overlaps u, and a transfer naming the
// party, voided record or not, with a transfer_timestamp in u. interval{}
// is all time, for a void. Parcels come first, then improvements, by ID,
// then transfers in time order. Records are named by public_id only.
func partyBlockers(ctx context.Context, tx pgx.Tx, partyID int64, u interval) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT kind, public_id, at FROM (
			SELECT 1 AS k, 'parcel' AS kind, p.public_id::text AS public_id, NULL::timestamptz AS at
			FROM core.parcel_parties x JOIN core.parcels p ON p.parcel_id = x.parcel_id
			WHERE x.party_id = $1 AND NOT p.is_voided AND x.legal_valid_range && tstzrange($2, $3, '[)')
			UNION
			SELECT 2, 'improvement', i.public_id::text, NULL
			FROM core.improvement_parties x JOIN core.improvements i ON i.improvement_id = x.improvement_id
			WHERE x.party_id = $1 AND NOT i.is_voided AND x.legal_valid_range && tstzrange($2, $3, '[)')
			UNION
			SELECT 3, 'transfer', t.public_id::text, t.transfer_timestamp
			FROM core.real_property_transfer_party_parcels x
			JOIN core.real_property_transfers t ON t.real_property_transfer_id = x.real_property_transfer_id
			WHERE x.party_id = $1 AND t.transfer_timestamp <@ tstzrange($2, $3, '[)')
			UNION
			SELECT 3, 'transfer', t.public_id::text, t.transfer_timestamp
			FROM core.real_property_transfer_party_improvements x
			JOIN core.real_property_transfers t ON t.real_property_transfer_id = x.real_property_transfer_id
			WHERE x.party_id = $1 AND t.transfer_timestamp <@ tstzrange($2, $3, '[)')
		) b
		ORDER BY k, at, public_id
		LIMIT $4`, partyID, u.from, u.to, maxBlockers+1)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var kind, id string
		var at *time.Time
		if err := r.Scan(&kind, &id, &at); err != nil {
			return "", err
		}
		if at != nil {
			return kind + " " + id + " on " + describeStart(at), nil
		}
		return kind + " " + id, nil
	})
}

// checkPartyBlockers fails a write with FailedPrecondition when anything
// depends on the party in u: "cannot <what> party <id>: still named by …".
func checkPartyBlockers(ctx context.Context, tx pgx.Tx, partyID int64, publicID string, u interval, what string) error {
	found, err := partyBlockers(ctx, tx, partyID, u)
	if err != nil || len(found) == 0 {
		return err
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
		"cannot %s party %s: still named by %s", what, publicID, listBlockers(found)))
}

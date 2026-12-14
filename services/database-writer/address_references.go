package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
)

// lockLiveAddress returns the internal ID of a non-voided address, sent by
// its public ID as field, locked FOR KEY SHARE: a concurrent RetireAddress or
// VoidAddress, which locks it FOR UPDATE, waits for this write, so it can't
// retire or void the address under it (docs/archive/parcel-writes/plan.md,
// finding 5). An unknown or voided address is InvalidArgument.
func lockLiveAddress(ctx context.Context, tx pgx.Tx, field, publicID string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx,
		`SELECT address_id FROM core.addresses WHERE public_id = $1::uuid AND NOT is_voided FOR KEY SHARE`,
		publicID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, connect.NewError(connect.CodeInvalidArgument,
			fmt.Errorf("%s %s not found, or voided", field, publicID))
	}
	return id, err
}

// checkAddressCovers fails a write that would have a record refer to an
// address at a legal time the address doesn't exist: the address's rows must
// cover [from, to) with no gap (docs/archive/parcel-writes/spec.md and
// docs/archive/party-writes/spec.md, References). addressID is the address's internal
// ID and publicID its public one, for the message; kind names the referring
// record ("parcel", "party").
func checkAddressCovers(ctx context.Context, tx pgx.Tx, addressID int64, publicID, kind string, from, to *time.Time) error {
	rows, err := addressTimeline.load(ctx, tx, addressID)
	if err != nil {
		return err
	}
	if gap := uncovered(rows, from, to); gap != nil {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"address %s doesn't exist over %s, which the %s's row would refer to it for", publicID, gap, kind))
	}
	return nil
}

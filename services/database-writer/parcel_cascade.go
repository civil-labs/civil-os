package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
)

// The cascade (docs/archive/parcel-writes/spec.md, Cascade): when an attribute write
// shortens a parcel's life, its child rows are trimmed out of the legal time
// it uncovers, U, in the same transaction. A child row that would be emptied
// or split, or a transfer in U, stops the write, and nothing changes.

// childAction is what the cascade does to one child row.
type childAction int

const (
	childUntouched childAction = iota // the row doesn't overlap U
	childTrimEnd                      // the row ends where U starts
	childTrimStart                    // the row starts where U ends
	childEmpty                        // the row lies inside U
	childSplit                        // the row has time on both sides of U
)

func (a childAction) String() string {
	return [...]string{"untouched", "trim end", "trim start", "empty", "split"}[a]
}

// classifyChild says what the cascade does to a child row [from, to) (nil
// from: unbounded below; nil to: open) when U is uncovered.
func classifyChild(from, to *time.Time, u interval) childAction {
	// The row overlaps U when it starts before U ends and ends after U starts.
	startsBeforeUEnds := u.to == nil || from == nil || from.Before(*u.to)
	endsAfterUStarts := u.from == nil || to == nil || to.After(*u.from)
	if !startsBeforeUEnds || !endsAfterUStarts {
		return childUntouched
	}
	before := startBefore(from, u.from)                    // time before U
	after := u.to != nil && (to == nil || to.After(*u.to)) // time after U
	switch {
	case before && after:
		return childSplit
	case before:
		return childTrimEnd
	case after:
		return childTrimStart
	}
	return childEmpty
}

// childTable is a table of a parcel's child rows. label is an SQL
// expression naming a row in messages, over the table as x and joins.
type childTable struct {
	table, rowID string
	joins        string
	filter       string // extra WHERE condition, or ""
	label        string
}

// parcelChildren are the tables the cascade trims, the geometry timeline
// first. Non-legal neighborhood definitions have no legal range.
var parcelChildren = []childTable{
	{table: "geo.parcel_geometry", rowID: "parcel_geometry_id",
		label: `'geometry row (feature ' || x.feature_id || ')'`},
	{table: "core.parcel_parties", rowID: "parcel_party_id",
		joins: `JOIN core.parties j ON j.party_id = x.party_id`,
		label: `'ownership by party ' || j.public_id`},
	{table: "core.parcel_affordances", rowID: "parcel_affordance_id",
		label: `'affordance ' || x.public_id`},
	{table: "core.parcel_neighborhood_definitions", rowID: "parcel_neighborhood_definition_id",
		joins:  `JOIN core.neighborhood_definitions j ON j.neighborhood_definition_id = x.neighborhood_definition_id`,
		filter: `x.is_legal`,
		label:  `'legal neighborhood definition ' || j.public_id`},
	{table: "core.parcel_improvements", rowID: "parcel_improvement_id",
		joins: `JOIN core.improvements j ON j.improvement_id = x.improvement_id`,
		label: `'link to improvement ' || j.public_id`},
	{table: "core.parcel_valuations", rowID: "parcel_valuation_id",
		joins: `JOIN core.valuations j ON j.valuation_id = x.valuation_id`,
		label: `'valuation ' || j.public_id`},
}

// maxBlockers is how many rows a refused cascade names.
const maxBlockers = 10

type childRow struct {
	id       int64
	from, to *time.Time
	label    string
}

// trim is one child row's new range.
type trim struct {
	table    childTable
	id       int64
	from, to *time.Time
}

// cascade trims the parcel's child rows out of U, or fails with
// FailedPrecondition naming up to maxBlockers rows that would be emptied
// or split and transfers in U, having written nothing. what says what the
// write does, for the message.
func cascade(ctx context.Context, tx pgx.Tx, parcelID int64, u interval, traceID, what string) error {
	var blockers []string
	var trims []trim
	for _, ct := range parcelChildren {
		where := ""
		if ct.filter != "" {
			where = " AND " + ct.filter
		}
		rows, err := tx.Query(ctx, `
			SELECT x.`+ct.rowID+`, lower(x.legal_valid_range), upper(x.legal_valid_range), `+ct.label+`
			FROM `+ct.table+` x `+ct.joins+`
			WHERE x.parcel_id = $1 AND x.legal_valid_range && tstzrange($2, $3, '[)')`+where+`
			ORDER BY lower(x.legal_valid_range) NULLS FIRST, x.`+ct.rowID, parcelID, u.from, u.to)
		if err != nil {
			return err
		}
		found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (childRow, error) {
			var c childRow
			return c, r.Scan(&c.id, &c.from, &c.to, &c.label)
		})
		if err != nil {
			return err
		}
		for _, c := range found {
			span := interval{c.from, c.to}.String()
			switch classifyChild(c.from, c.to, u) {
			case childTrimEnd:
				trims = append(trims, trim{ct, c.id, c.from, u.from})
			case childTrimStart:
				trims = append(trims, trim{ct, c.id, u.to, c.to})
			case childEmpty:
				blockers = append(blockers, c.label+" over "+span+" would be emptied")
			case childSplit:
				blockers = append(blockers, c.label+" over "+span+" would be split")
			}
		}
	}

	transfers, err := transfersIn(ctx, tx, parcelID, u)
	if err != nil {
		return err
	}
	blockers = append(blockers, transfers...)

	if len(blockers) > 0 {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf(
			"cannot %s: the parcel wouldn't exist over %s, but %s. Change those first",
			what, u, listBlockers(blockers)))
	}
	for _, t := range trims {
		if _, err := tx.Exec(ctx, `
			UPDATE `+t.table.table+` SET legal_valid_range = tstzrange($2, $3, '[)'), trace_id = $4
			WHERE `+t.table.rowID+` = $1`, t.id, t.from, t.to, traceID); err != nil {
			return err
		}
	}
	return nil
}

// transfersIn names up to maxBlockers+1 transfers that name the parcel with
// a transfer_timestamp in u, in time order.
func transfersIn(ctx context.Context, tx pgx.Tx, parcelID int64, u interval) ([]string, error) {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT t.public_id::text, t.transfer_timestamp
		FROM core.real_property_transfer_party_parcels tp
		JOIN core.real_property_transfers t ON t.real_property_transfer_id = tp.real_property_transfer_id
		WHERE tp.parcel_id = $1 AND t.transfer_timestamp <@ tstzrange($2, $3, '[)')
		ORDER BY t.transfer_timestamp, t.public_id::text
		LIMIT $4`, parcelID, u.from, u.to, maxBlockers+1)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
		var id string
		var at time.Time
		err := r.Scan(&id, &at)
		return "transfer " + id + " on " + describeStart(&at), err
	})
}

// listBlockers joins up to maxBlockers of found, noting any more.
func listBlockers(found []string) string {
	if len(found) > maxBlockers {
		return strings.Join(found[:maxBlockers], "; ") + ", and more"
	}
	return strings.Join(found, "; ")
}

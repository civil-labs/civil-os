package datasetexport

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// snapshot is the export's transaction, with the temporary tables that hold
// which records and versions the dataset has, so every file reads the same
// sets.
type snapshot struct {
	tx   pgx.Tx
	args pgx.NamedArgs
}

// queryArgs are the request's values, as the SQL in this package names them.
func queryArgs(req Request) pgx.NamedArgs {
	args := pgx.NamedArgs{
		"legal_as_of":       req.LegalAsOf,
		"sales_since":       req.SalesSince,
		"transfer_code_ids": nil,
		"valuation_id":      nil,
	}
	if len(req.TransferCodeIDs) > 0 {
		ids := make([]string, len(req.TransferCodeIDs))
		for i, id := range req.TransferCodeIDs {
			ids[i] = id.String()
		}
		args["transfer_code_ids"] = ids
	}
	if req.ValuationID != nil {
		args["valuation_id"] = req.ValuationID.String()
	}
	return args
}

// open creates and fills the temporary tables, and returns the snapshot's
// system time. Postgres refuses CREATE TEMP TABLE in a read-only transaction,
// so they are created first and the transaction made read-only after.
func (s snapshot) open(ctx context.Context) (time.Time, error) {
	for _, t := range tempTables {
		if _, err := s.tx.Exec(ctx, `CREATE TEMP TABLE `+t.name+` (`+t.columns+`) ON COMMIT DROP`); err != nil {
			return time.Time{}, fmt.Errorf("create %s: %w", t.name, err)
		}
	}
	if _, err := s.tx.Exec(ctx, `SET TRANSACTION READ ONLY`); err != nil {
		return time.Time{}, fmt.Errorf("make the snapshot read-only: %w", err)
	}
	for _, t := range tempTables {
		if _, err := s.tx.Exec(ctx, `INSERT INTO pg_temp.`+t.name+` `+t.fill, s.args); err != nil {
			return time.Time{}, fmt.Errorf("fill %s: %w", t.name, err)
		}
		if _, err := s.tx.Exec(ctx, `ANALYZE pg_temp.`+t.name); err != nil {
			return time.Time{}, fmt.Errorf("analyze %s: %w", t.name, err)
		}
	}
	var readAt time.Time
	if err := s.tx.QueryRow(ctx, `SELECT now()`).Scan(&readAt); err != nil {
		return time.Time{}, fmt.Errorf("read the snapshot's time: %w", err)
	}
	return readAt, nil
}

type tempTable struct {
	name    string
	columns string
	// fill is the SELECT that fills it. It may read the tables before it.
	fill string
}

// tempTables decide what the dataset holds (docs/archive/modeling-datasets/spec.md,
// What a dataset holds and Versions). A "point" is a legal time at which a
// record's versions are wanted: legal_as_of, or the date of a sale in the
// dataset that reaches the record.
var tempTables = []tempTable{
	{
		// Improvements reads hide: voided, or only ever on voided parcels.
		name:    "dataset_hidden_improvements",
		columns: `improvement_id bigint NOT NULL`,
		fill: `
			SELECT i.improvement_id FROM core.improvements i WHERE i.is_voided
			UNION
			SELECT pi.improvement_id FROM core.parcel_improvements pi
			JOIN core.parcels p ON p.parcel_id = pi.parcel_id
			GROUP BY pi.improvement_id HAVING bool_and(p.is_voided)`,
	},
	{
		// A sale is left out when it has property and all of it is hidden.
		// One with no property recorded stays.
		name:    "dataset_sales",
		columns: `real_property_transfer_id bigint NOT NULL, transfer_timestamp timestamptz NOT NULL`,
		fill: `
			WITH candidates AS MATERIALIZED (
				SELECT t.real_property_transfer_id, t.transfer_timestamp
				FROM core.real_property_transfers t
				WHERE t.transfer_timestamp BETWEEN @sales_since::timestamptz AND @legal_as_of::timestamptz
				  AND (@transfer_code_ids::uuid[] IS NULL OR t.real_property_transfer_id IN (
					SELECT ca.real_property_transfer_id
					FROM core.real_property_transfer_code_assignments ca
					JOIN core.real_property_transfer_codes c USING (real_property_transfer_code_id)
					WHERE c.public_id = ANY(@transfer_code_ids::uuid[])))
			), property AS (
				SELECT x.real_property_transfer_id, NOT p.is_voided AS visible
				FROM core.real_property_transfer_party_parcels x
				JOIN core.parcels p ON p.parcel_id = x.parcel_id
				UNION ALL
				SELECT x.real_property_transfer_id, h.improvement_id IS NULL
				FROM core.real_property_transfer_party_improvements x
				LEFT JOIN pg_temp.dataset_hidden_improvements h ON h.improvement_id = x.improvement_id
			)
			SELECT c.real_property_transfer_id, c.transfer_timestamp
			FROM candidates c LEFT JOIN property USING (real_property_transfer_id)
			GROUP BY c.real_property_transfer_id, c.transfer_timestamp
			HAVING COALESCE(bool_or(property.visible), true)`,
	},
	{
		name:    "dataset_parcels",
		columns: `parcel_id bigint NOT NULL`,
		fill: `
			SELECT pa.parcel_id FROM core.parcel_attributes pa
			JOIN core.parcels p ON p.parcel_id = pa.parcel_id AND NOT p.is_voided
			WHERE pa.legal_valid_range @> @legal_as_of::timestamptz
			UNION
			SELECT x.parcel_id FROM core.real_property_transfer_party_parcels x
			JOIN pg_temp.dataset_sales USING (real_property_transfer_id)
			JOIN core.parcels p ON p.parcel_id = x.parcel_id AND NOT p.is_voided`,
	},
	{
		name:    "dataset_parcel_points",
		columns: `parcel_id bigint NOT NULL, legal_at timestamptz NOT NULL`,
		fill: `
			SELECT parcel_id, @legal_as_of::timestamptz FROM pg_temp.dataset_parcels
			UNION
			SELECT x.parcel_id, s.transfer_timestamp
			FROM core.real_property_transfer_party_parcels x
			JOIN pg_temp.dataset_sales s USING (real_property_transfer_id)
			JOIN pg_temp.dataset_parcels USING (parcel_id)`,
	},
	{
		// An improvement is reached through a parcel it is on at one of the
		// parcel's points, or by a sale of its own.
		name:    "dataset_improvements",
		columns: `improvement_id bigint NOT NULL`,
		fill: `
			(SELECT pi.improvement_id FROM core.parcel_improvements pi
			JOIN pg_temp.dataset_parcel_points x ON x.parcel_id = pi.parcel_id AND pi.legal_valid_range @> x.legal_at
			UNION
			SELECT x.improvement_id FROM core.real_property_transfer_party_improvements x
			JOIN pg_temp.dataset_sales USING (real_property_transfer_id))
			EXCEPT
			SELECT improvement_id FROM pg_temp.dataset_hidden_improvements`,
	},
	{
		name:    "dataset_improvement_points",
		columns: `improvement_id bigint NOT NULL, legal_at timestamptz NOT NULL`,
		fill: `
			SELECT improvement_id, @legal_as_of::timestamptz FROM pg_temp.dataset_improvements
			UNION
			SELECT pi.improvement_id, x.legal_at FROM core.parcel_improvements pi
			JOIN pg_temp.dataset_improvements USING (improvement_id)
			JOIN pg_temp.dataset_parcel_points x ON x.parcel_id = pi.parcel_id AND pi.legal_valid_range @> x.legal_at
			UNION
			SELECT x.improvement_id, s.transfer_timestamp
			FROM core.real_property_transfer_party_improvements x
			JOIN pg_temp.dataset_sales s USING (real_property_transfer_id)
			JOIN pg_temp.dataset_improvements USING (improvement_id)`,
	},
	{
		// The versions that the parcels file holds, which the properties and
		// the lookups are found from too.
		name:    "dataset_parcel_attributes",
		columns: `parcel_attribute_id bigint NOT NULL`,
		fill: `
			SELECT pa.parcel_attribute_id FROM core.parcel_attributes pa
			WHERE EXISTS (SELECT 1 FROM pg_temp.dataset_parcel_points x
				WHERE x.parcel_id = pa.parcel_id AND pa.legal_valid_range @> x.legal_at)`,
	},
	{
		name:    "dataset_improvement_attributes",
		columns: `improvement_attribute_id bigint NOT NULL`,
		fill: `
			SELECT ia.improvement_attribute_id FROM core.improvement_attributes ia
			WHERE EXISTS (SELECT 1 FROM pg_temp.dataset_improvement_points x
				WHERE x.improvement_id = ia.improvement_id AND ia.legal_valid_range @> x.legal_at)`,
	},
	{
		name:    "dataset_addresses",
		columns: `address_id bigint NOT NULL, address_attribute_id bigint NOT NULL`,
		fill: lookupVersion("core.address_attributes", "core.addresses", "address_id", "address_attribute_id", `
			SELECT pa.address_id FROM core.parcel_attributes pa
			JOIN pg_temp.dataset_parcel_attributes USING (parcel_attribute_id)
			UNION
			SELECT ia.address_id FROM core.improvement_attributes ia
			JOIN pg_temp.dataset_improvement_attributes USING (improvement_attribute_id)`),
	},
	{
		name:    "dataset_conditions",
		columns: `improvement_condition_id bigint NOT NULL, improvement_condition_attribute_id bigint NOT NULL`,
		fill: lookupVersion("core.improvement_condition_attributes", "core.improvement_conditions",
			"improvement_condition_id", "improvement_condition_attribute_id", `
			SELECT ia.improvement_condition_id FROM core.improvement_attributes ia
			JOIN pg_temp.dataset_improvement_attributes USING (improvement_attribute_id)`),
	},
	{
		name:    "dataset_qualities",
		columns: `improvement_quality_id bigint NOT NULL, improvement_quality_attribute_id bigint NOT NULL`,
		fill: lookupVersion("core.improvement_quality_attributes", "core.improvement_qualities",
			"improvement_quality_id", "improvement_quality_attribute_id", `
			SELECT ia.improvement_quality_id FROM core.improvement_attributes ia
			JOIN pg_temp.dataset_improvement_attributes USING (improvement_attribute_id)`),
	},
}

// lookupVersion picks one version of each lookup record that used selects:
// the one in effect at legal_as_of, or the last before it. Versions never
// overlap, so that is the latest to start by then. A record that is voided,
// or has no version by then, gets none, and the files' keys to it are null.
func lookupVersion(attributes, records, key, attributeKey, used string) string {
	return `
		SELECT DISTINCT ON (v.` + key + `) v.` + key + `, v.` + attributeKey + `
		FROM ` + attributes + ` v
		JOIN ` + records + ` r ON r.` + key + ` = v.` + key + ` AND NOT r.is_voided
		WHERE v.` + key + ` IN (` + used + `)
		  AND NOT isempty(v.legal_valid_range)
		  AND COALESCE(lower(v.legal_valid_range), '-infinity') <= @legal_as_of::timestamptz
		ORDER BY v.` + key + `, COALESCE(lower(v.legal_valid_range), '-infinity') DESC`
}

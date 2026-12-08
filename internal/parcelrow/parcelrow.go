// Package parcelrow reads a parcel as of one attribute row, with its legal
// bounds and etag, and a parcel's geometry row (docs/archive/parcel-writes/spec.md).
// The database reader uses it for reads and the database writer to return
// the rows it wrote, so a write returns exactly what a read would.
//
// ParcelDetails is read inside the reader's improvement-summary query, so
// this package gives the SQL for its half of that query (DetailsColumns and
// DetailsJoins) and a Details value to scan it into, rather than a whole
// query (docs/archive/parcel-writes/plan.md, finding 2).
package parcelrow

import (
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/civil-labs/civil-os/internal/etag"
	parcelsv1 "github.com/civil-labs/civil-os/internal/gen/go/civil/mesh/parcels/v1"
)

// The database stores metres and square metres; the API speaks feet and
// square feet. The writer divides by these, so a value written in feet reads
// back unchanged.
const (
	FeetPerMeter             = 3.28084
	SquareFeetPerSquareMeter = 10.7639
)

// DetailsColumns selects one parcel's ParcelDetails for Details.Dest. The
// query must define a matched_parcels CTE with the parcels' parcel_id, join
// core.parcels p to it, and add DetailsJoins. It reads at legal time $1,
// with valuation $2 and neighborhood definition $3 (both uuid, null for
// none).
const DetailsColumns = `p.public_id::text,
			LEFT(aa.formatted_address, 1024) AS safe_address,
			-- Only an address with attributes at the legal time is readable.
			CASE WHEN aa.address_id IS NOT NULL THEN a.public_id::text END,
			LEFT(parties_agg.primary_owner_name, 128) AS safe_primary_owner_name,
			LEFT(parties_agg.primary_owner_address, 256) AS safe_primary_owner_address,
			parties_agg.party_ids,
			pa.land_area_sq_m,
			pa.frontage_m,
			pa.depth_m,
			lu.public_id::text,
			n.public_id::text,
			aff.zoning_public_ids,
			pv_agg.market_land_value,
			pv_agg.assessed_land_value,
			pa.properties::text,
			pg.feature_id,
			lower(pa.legal_valid_range),
			upper(pa.legal_valid_range),
			pa.system_updated_at`

// DetailsJoins joins p to its attribute row pa at $1, which a parcel must
// have, and to its geometry row pg, which it may not
// (docs/archive/parcel-writes/spec.md, Reads), and to the rows DetailsColumns reads.
const DetailsJoins = `
		LEFT JOIN geo.parcel_geometry pg ON p.parcel_id = pg.parcel_id AND pg.legal_valid_range @> $1::timestamptz
		JOIN core.parcel_attributes pa ON p.parcel_id = pa.parcel_id AND pa.legal_valid_range @> $1::timestamptz
		LEFT JOIN core.addresses a ON pa.address_id = a.address_id AND NOT a.is_voided
		LEFT JOIN core.address_attributes aa ON a.address_id = aa.address_id AND aa.legal_valid_range @> $1::timestamptz
		LEFT JOIN core.land_uses lu ON pa.land_use_id = lu.land_use_id

		LEFT JOIN (
			SELECT
				pp.parcel_id,
				array_agg(pty.public_id::text ORDER BY pp.ownership_share DESC, pty.party_id ASC) AS party_ids,
				(array_agg(pa_attr.name ORDER BY pp.ownership_share DESC, pty.party_id ASC))[1] AS primary_owner_name,
				(array_agg(p_aa.formatted_address ORDER BY pp.ownership_share DESC, pty.party_id ASC))[1] AS primary_owner_address
			FROM core.parcel_parties pp
			-- Only parties visible at the legal time: not voided, with
			-- attributes then (one row each, by the exclusion constraint).
			JOIN core.parties pty ON pp.party_id = pty.party_id AND NOT pty.is_voided
			JOIN core.party_attributes pa_attr ON pty.party_id = pa_attr.party_id AND pa_attr.legal_valid_range @> $1::timestamptz
			LEFT JOIN core.addresses p_a ON pa_attr.address_id = p_a.address_id AND NOT p_a.is_voided
			LEFT JOIN core.address_attributes p_aa ON p_a.address_id = p_aa.address_id AND p_aa.legal_valid_range @> $1::timestamptz
			WHERE pp.parcel_id = ANY(ARRAY(SELECT parcel_id FROM matched_parcels))
				AND pp.legal_valid_range @> $1::timestamptz
			GROUP BY pp.parcel_id
		) parties_agg ON p.parcel_id = parties_agg.parcel_id

		-- Neighborhood Definition Joins
		LEFT JOIN core.neighborhood_definitions nd
			ON nd.public_id = $3::uuid
		LEFT JOIN core.parcel_neighborhood_definitions pnd
			ON p.parcel_id = pnd.parcel_id
			AND pnd.neighborhood_definition_id = nd.neighborhood_definition_id
			AND (pnd.legal_valid_range @> $1::timestamptz OR pnd.legal_valid_range IS NULL)
		LEFT JOIN core.neighborhoods n
			ON pnd.neighborhood_id = n.neighborhood_id

		-- Aggregated Affordances Subquery
		LEFT JOIN (
			SELECT
				pa.parcel_id,
				array_remove(array_agg(DISTINCT z.public_id::text), NULL) AS zoning_public_ids
			FROM core.parcel_affordances pa
			LEFT JOIN core.zoning z ON pa.zoning_id = z.zoning_id
			WHERE pa.parcel_id = ANY(ARRAY(SELECT parcel_id FROM matched_parcels))
				AND pa.legal_valid_range @> $1::timestamptz
			GROUP BY pa.parcel_id
		) aff ON p.parcel_id = aff.parcel_id

		-- Aggregated Parcel Valuations Subquery
		LEFT JOIN (
			SELECT
				pv.parcel_id,
				pv.market_value::numeric(19,4)::text AS market_land_value,
				pv.assessed_value::numeric(19,4)::text AS assessed_land_value
			FROM core.parcel_valuations pv
			JOIN core.valuations v ON pv.valuation_id = v.valuation_id
			WHERE $2::uuid IS NOT NULL
				AND v.public_id = $2::uuid
				AND pv.legal_valid_range @> $1::timestamptz
		) pv_agg ON p.parcel_id = pv_agg.parcel_id`

// Details holds one row selected with DetailsColumns.
type Details struct {
	parcelID                      string
	address, addressID            *string
	ownerName, ownerAddress       *string
	partyIDs                      []string
	areaSqM, frontageM, depthM    *float64
	landUseID, neighborhoodID     *string
	zoningIDs                     []string
	marketLandValue, assessedLand *string
	properties                    *string
	featureID                     *int64
	legalFrom, legalTo            *time.Time
	version                       time.Time
}

// Dest returns the scan destinations for DetailsColumns, in order. A query
// that selects more columns after them appends its own.
func (d *Details) Dest() []any {
	return []any{&d.parcelID, &d.address, &d.addressID, &d.ownerName, &d.ownerAddress, &d.partyIDs,
		&d.areaSqM, &d.frontageM, &d.depthM, &d.landUseID, &d.neighborhoodID, &d.zoningIDs,
		&d.marketLandValue, &d.assessedLand, &d.properties, &d.featureID,
		&d.legalFrom, &d.legalTo, &d.version}
}

// ParcelID is the scanned parcel's public ID.
func (d *Details) ParcelID() string { return d.parcelID }

// Build returns the scanned ParcelDetails, in feet and square feet.
func (d *Details) Build() *parcelsv1.ParcelDetails {
	out := &parcelsv1.ParcelDetails{
		ParcelId:            d.parcelID,
		FeatureId:           d.featureID,
		FormattedAddress:    d.address,
		AddressId:           d.addressID,
		PrimaryOwnerName:    d.ownerName,
		PrimaryOwnerAddress: d.ownerAddress,
		PartyIds:            nonNil(d.partyIDs),
		LandUseId:           d.landUseID,
		NeighborhoodId:      d.neighborhoodID,
		LandAreaSqFt:        times(d.areaSqM, SquareFeetPerSquareMeter),
		FrontageFt:          times(d.frontageM, FeetPerMeter),
		DepthFt:             times(d.depthM, FeetPerMeter),
		ZoningIds:           nonNil(d.zoningIDs),
		MarketLandValue:     d.marketLandValue,
		AssessedLandValue:   d.assessedLand,
		Properties:          d.properties,
		Etag:                etag.Encode(etag.KindParcelAttributes, d.legalFrom, d.version),
	}
	if d.legalFrom != nil {
		out.LegalValidFrom = timestamppb.New(*d.legalFrom)
	}
	if d.legalTo != nil {
		out.LegalValidTo = timestamppb.New(*d.legalTo)
	}
	return out
}

// GeometryColumns selects one geometry row for ScanGeometry, over the parcel
// p and its geometry row pg. Extension functions name their schema, so the
// query doesn't depend on the session's search_path.
const GeometryColumns = `p.public_id::text, pg.feature_id,
		extensions.ST_AsGeoJSON(pg.geom_web), extensions.ST_AsText(pg.geom_legal), pg.local_srid,
		lower(pg.legal_valid_range), upper(pg.legal_valid_range), pg.system_updated_at`

// ScanGeometry builds a ParcelGeometry from a row selected with
// GeometryColumns.
func ScanGeometry(row pgx.Row) (*parcelsv1.ParcelGeometry, error) {
	g := &parcelsv1.ParcelGeometry{}
	var legalFrom, legalTo *time.Time
	var version time.Time
	if err := row.Scan(&g.ParcelId, &g.FeatureId, &g.WebGeometry, &g.LegalGeometry, &g.LocalSrid,
		&legalFrom, &legalTo, &version); err != nil {
		return nil, err
	}
	if legalFrom != nil {
		g.LegalValidFrom = timestamppb.New(*legalFrom)
	}
	if legalTo != nil {
		g.LegalValidTo = timestamppb.New(*legalTo)
	}
	g.Etag = etag.Encode(etag.KindParcelGeometry, legalFrom, version)
	return g, nil
}

func times(v *float64, factor float64) *float64 {
	if v == nil {
		return nil
	}
	out := *v * factor
	return &out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

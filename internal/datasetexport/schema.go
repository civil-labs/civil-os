package datasetexport

import (
	"fmt"

	"github.com/apache/arrow-go/v18/arrow"
)

// SchemaVersion is the version of the files and columns below, as
// major.minor (docs/archive/modeling-datasets/spec.md, Field names). Adding a file or
// column raises the minor version, and anything else the major one.
const SchemaVersion = "1.0"

// Format is a file's format, as the manifest names it.
type Format string

const (
	Parquet    Format = "parquet"
	GeoParquet Format = "geoparquet"
	JSON       Format = "json"
)

// Extension is the format's file name extension, without its dot.
func (f Format) Extension() string {
	if f == JSON {
		return "json"
	}
	return "parquet"
}

// ContentType is the format's media type.
func (f Format) ContentType() string {
	if f == JSON {
		return "application/json"
	}
	return "application/vnd.apache.parquet"
}

type kind int

const (
	kindString kind = iota
	kindTimestamp
	kindDouble
	kindInt32
	kindBoolean
	kindDecimal
	kindGeometry
)

// columnType is a column's type in the files. The query must return the
// matching Postgres type: text, timestamptz, float8, int4, bool, numeric, or
// bytea holding WKB.
type columnType struct {
	kind             kind
	precision, scale int32 // kindDecimal only
}

var (
	typeString    = columnType{kind: kindString}
	typeTimestamp = columnType{kind: kindTimestamp}
	typeDouble    = columnType{kind: kindDouble}
	typeInt32     = columnType{kind: kindInt32}
	typeBoolean   = columnType{kind: kindBoolean}
	typeMoney     = columnType{kind: kindDecimal, precision: 19, scale: 4}
	typeModifier  = columnType{kind: kindDecimal, precision: 5, scale: 4}
	// A sum of numeric(5,4) shares.
	typeShare    = columnType{kind: kindDecimal, precision: 9, scale: 4}
	typeGeometry = columnType{kind: kindGeometry}
)

// String is the type's name in the manifest.
func (t columnType) String() string {
	switch t.kind {
	case kindString:
		return "string"
	case kindTimestamp:
		return "timestamp"
	case kindDouble:
		return "double"
	case kindInt32:
		return "int32"
	case kindBoolean:
		return "boolean"
	case kindDecimal:
		return fmt.Sprintf("decimal(%d,%d)", t.precision, t.scale)
	case kindGeometry:
		return "geometry"
	}
	panic(fmt.Sprintf("datasetexport: unknown column kind %d", t.kind))
}

func (t columnType) arrow() arrow.DataType {
	switch t.kind {
	case kindString:
		return arrow.BinaryTypes.String
	case kindTimestamp:
		return &arrow.TimestampType{Unit: arrow.Microsecond, TimeZone: "UTC"}
	case kindDouble:
		return arrow.PrimitiveTypes.Float64
	case kindInt32:
		return arrow.PrimitiveTypes.Int32
	case kindBoolean:
		return arrow.FixedWidthTypes.Boolean
	case kindDecimal:
		return &arrow.Decimal128Type{Precision: t.precision, Scale: t.scale}
	case kindGeometry:
		return arrow.BinaryTypes.Binary
	}
	panic(fmt.Sprintf("datasetexport: unknown column kind %d", t.kind))
}

// column is one column of a file.
type column struct {
	name     string
	typ      columnType
	nullable bool
	// expr is the SQL that reads it, over the file's from. Empty for a
	// column made from a properties key.
	expr string
	// property is the properties key the column holds, when isProperty (a key
	// may be empty). jsonText is true when it holds the values' JSON text.
	property   string
	isProperty bool
	jsonText   bool
}

// fileDef is one file of the dataset. Its query, its Arrow schema and its
// manifest entry all come from it.
type fileDef struct {
	name    string
	format  Format
	columns []column
	// from is the SQL after SELECT <columns> FROM, up to ORDER BY. It may use
	// @legal_as_of and @valuation_id, and the temporary tables in snapshot.go.
	from string
	// orderBy makes a file's rows come in the same order every time.
	orderBy string
	// properties is the SQL of the free JSON whose keys become columns.
	properties string
	// valuation marks a file written only when the request names a valuation.
	valuation bool
}

// arrowSchema is the file's Arrow schema.
func (f fileDef) arrowSchema() *arrow.Schema {
	fields := make([]arrow.Field, len(f.columns))
	for i, c := range f.columns {
		fields[i] = arrow.Field{Name: c.name, Type: c.typ.arrow(), Nullable: c.nullable}
	}
	return arrow.NewSchema(fields, nil)
}

func col(name string, typ columnType, expr string) column {
	return column{name: name, typ: typ, expr: expr}
}

func nullable(name string, typ columnType, expr string) column {
	return column{name: name, typ: typ, expr: expr, nullable: true}
}

// validFrom and validTo are a version's legal bounds, null when open.
func validFrom(rng string) column {
	return nullable("valid_from", typeTimestamp, "NULLIF(lower("+rng+"), '-infinity')")
}

func validTo(rng string) column {
	return nullable("valid_to", typeTimestamp, "NULLIF(upper("+rng+"), 'infinity')")
}

// The keys the lookup files hold: those the other files refer to.
const (
	usedLandUses = `SELECT pa.land_use_id FROM core.parcel_attributes pa
		JOIN pg_temp.dataset_parcel_attributes USING (parcel_attribute_id)`
	usedNeighborhoods = `SELECT pn.neighborhood_id FROM core.parcel_neighborhoods pn WHERE ` + neighborhoodVersion
	usedTransferCodes = `SELECT ca.real_property_transfer_code_id FROM core.real_property_transfer_code_assignments ca
		JOIN pg_temp.dataset_sales USING (real_property_transfer_id)`

	neighborhoodVersion = `EXISTS (SELECT 1 FROM pg_temp.dataset_parcel_points x
		WHERE x.parcel_id = pn.parcel_id AND pn.legal_valid_range @> x.legal_at)`
)

// files is every Parquet file of the schema version, in the order they are
// written: records first, then the lookups they refer to. The manifest is
// written after them.
var files = []fileDef{
	{
		name: "parcels", format: Parquet,
		columns: []column{
			col("parcel_id", typeString, "p.public_id::text"),
			nullable("legacy_id", typeString, "p.legacy_id"),
			validFrom("pa.legal_valid_range"),
			validTo("pa.legal_valid_range"),
			col("land_use_id", typeString, "lu.public_id::text"),
			nullable("address_id", typeString, "a.public_id::text"),
			nullable("land_area_sq_m", typeDouble, "pa.land_area_sq_m"),
			nullable("frontage_m", typeDouble, "pa.frontage_m"),
			nullable("depth_m", typeDouble, "pa.depth_m"),
		},
		properties: "pa.properties",
		from: `core.parcel_attributes pa
			JOIN pg_temp.dataset_parcel_attributes USING (parcel_attribute_id)
			JOIN core.parcels p ON p.parcel_id = pa.parcel_id
			JOIN core.land_uses lu ON lu.land_use_id = pa.land_use_id
			LEFT JOIN pg_temp.dataset_addresses da ON da.address_id = pa.address_id
			LEFT JOIN core.addresses a ON a.address_id = da.address_id`,
		orderBy: "pa.parcel_id, lower(pa.legal_valid_range) NULLS FIRST",
	},
	{
		name: "parcel_geometry", format: GeoParquet,
		columns: []column{
			col("parcel_id", typeString, "p.public_id::text"),
			validFrom("pg.legal_valid_range"),
			validTo("pg.legal_valid_range"),
			col(geometryColumn, typeGeometry, "extensions.ST_AsBinary(pg.geom_web, 'NDR')"),
			nullable("centroid_longitude", typeDouble, "extensions.ST_X(extensions.ST_Centroid(pg.geom_web))"),
			nullable("centroid_latitude", typeDouble, "extensions.ST_Y(extensions.ST_Centroid(pg.geom_web))"),
			col("geodesic_area_sq_m", typeDouble, "extensions.ST_Area(pg.geom_web::extensions.geography)"),
		},
		from: `geo.parcel_geometry pg
			JOIN core.parcels p ON p.parcel_id = pg.parcel_id
			WHERE EXISTS (SELECT 1 FROM pg_temp.dataset_parcel_points x
				WHERE x.parcel_id = pg.parcel_id AND pg.legal_valid_range @> x.legal_at)`,
		orderBy: "pg.parcel_id, lower(pg.legal_valid_range) NULLS FIRST",
	},
	{
		name: "parcel_neighborhoods", format: Parquet,
		columns: []column{
			col("parcel_id", typeString, "p.public_id::text"),
			col("neighborhood_id", typeString, "n.public_id::text"),
			validFrom("pn.legal_valid_range"),
			validTo("pn.legal_valid_range"),
		},
		from: `core.parcel_neighborhoods pn
			JOIN core.parcels p ON p.parcel_id = pn.parcel_id
			JOIN core.neighborhoods n ON n.neighborhood_id = pn.neighborhood_id
			WHERE ` + neighborhoodVersion,
		orderBy: "pn.parcel_id, pn.neighborhood_definition_id, lower(pn.legal_valid_range) NULLS FIRST",
	},
	{
		name: "improvements", format: Parquet,
		columns: []column{
			col("improvement_id", typeString, "i.public_id::text"),
			nullable("legacy_id", typeString, "i.legacy_id"),
			validFrom("ia.legal_valid_range"),
			validTo("ia.legal_valid_range"),
			col("improvement_type_id", typeString, "it.public_id::text"),
			nullable("improvement_condition_id", typeString, "ic.public_id::text"),
			nullable("improvement_quality_id", typeString, "iq.public_id::text"),
			nullable("address_id", typeString, "a.public_id::text"),
			nullable("area_sq_m", typeDouble, "ia.area_sq_m"),
			nullable("full_bathrooms", typeInt32, "ia.full_bathrooms"),
			nullable("half_bathrooms", typeInt32, "ia.half_bathrooms"),
			nullable("bedrooms", typeInt32, "ia.bedrooms"),
			nullable("year_built", typeInt32, "ia.year_built"),
			nullable("effective_year_built", typeInt32, "ia.effective_year_built"),
			nullable("units", typeInt32, "ia.units"),
			nullable("depreciation_modifier_override", typeModifier, "ia.depreciation_modifier_override"),
			nullable("quality_adjustment_modifier_override", typeDouble, "ia.quality_adjustment_modifier_override"),
		},
		properties: "ia.properties",
		from: `core.improvement_attributes ia
			JOIN pg_temp.dataset_improvement_attributes USING (improvement_attribute_id)
			JOIN core.improvements i ON i.improvement_id = ia.improvement_id
			JOIN core.improvement_types it ON it.improvement_type_id = ia.improvement_type_id
			LEFT JOIN pg_temp.dataset_conditions dc ON dc.improvement_condition_id = ia.improvement_condition_id
			LEFT JOIN core.improvement_conditions ic ON ic.improvement_condition_id = dc.improvement_condition_id
			LEFT JOIN pg_temp.dataset_qualities dq ON dq.improvement_quality_id = ia.improvement_quality_id
			LEFT JOIN core.improvement_qualities iq ON iq.improvement_quality_id = dq.improvement_quality_id
			LEFT JOIN pg_temp.dataset_addresses da ON da.address_id = ia.address_id
			LEFT JOIN core.addresses a ON a.address_id = da.address_id`,
		orderBy: "ia.improvement_id, lower(ia.legal_valid_range) NULLS FIRST",
	},
	{
		// A link is reached through its improvement's points, which include
		// its parcel's: a sale of a parcel reaches the improvements on it then.
		name: "parcel_improvements", format: Parquet,
		columns: []column{
			col("parcel_id", typeString, "p.public_id::text"),
			col("improvement_id", typeString, "i.public_id::text"),
			col("is_primary", typeBoolean, "pi.is_primary"),
			validFrom("pi.legal_valid_range"),
			validTo("pi.legal_valid_range"),
		},
		from: `core.parcel_improvements pi
			JOIN pg_temp.dataset_parcels USING (parcel_id)
			JOIN core.parcels p ON p.parcel_id = pi.parcel_id
			JOIN core.improvements i ON i.improvement_id = pi.improvement_id
			WHERE EXISTS (SELECT 1 FROM pg_temp.dataset_improvement_points x
				WHERE x.improvement_id = pi.improvement_id AND pi.legal_valid_range @> x.legal_at)`,
		orderBy: "pi.parcel_id, pi.improvement_id, lower(pi.legal_valid_range) NULLS FIRST",
	},
	{
		name: "sales", format: Parquet,
		columns: []column{
			col("sale_id", typeString, "t.public_id::text"),
			nullable("legacy_id", typeString, "t.legacy_id"),
			col("transfer_timestamp", typeTimestamp, "t.transfer_timestamp"),
			nullable("transfer_amount", typeMoney, "t.transfer_amount"),
			nullable("deed_book", typeString, "t.deed_book"),
			nullable("deed_page", typeString, "t.deed_page"),
		},
		from: `core.real_property_transfers t
			JOIN pg_temp.dataset_sales USING (real_property_transfer_id)`,
		orderBy: "t.transfer_timestamp, t.real_property_transfer_id",
	},
	{
		// A sale with no grantee recorded has no share.
		name: "sale_parcels", format: Parquet,
		columns: []column{
			col("sale_id", typeString, "t.public_id::text"),
			col("parcel_id", typeString, "p.public_id::text"),
			nullable("transferred_share", typeShare, "sum(x.transferred_share) FILTER (WHERE NOT x.is_grantor)"),
		},
		from: `core.real_property_transfer_party_parcels x
			JOIN pg_temp.dataset_sales s USING (real_property_transfer_id)
			JOIN core.real_property_transfers t USING (real_property_transfer_id)
			JOIN core.parcels p ON p.parcel_id = x.parcel_id AND NOT p.is_voided
			GROUP BY t.real_property_transfer_id, p.parcel_id`,
		orderBy: "t.real_property_transfer_id, p.parcel_id",
	},
	{
		name: "sale_improvements", format: Parquet,
		columns: []column{
			col("sale_id", typeString, "t.public_id::text"),
			col("improvement_id", typeString, "i.public_id::text"),
			nullable("transferred_share", typeShare, "sum(x.transferred_share) FILTER (WHERE NOT x.is_grantor)"),
		},
		from: `core.real_property_transfer_party_improvements x
			JOIN pg_temp.dataset_sales s USING (real_property_transfer_id)
			JOIN pg_temp.dataset_improvements USING (improvement_id)
			JOIN core.real_property_transfers t USING (real_property_transfer_id)
			JOIN core.improvements i ON i.improvement_id = x.improvement_id
			GROUP BY t.real_property_transfer_id, i.improvement_id`,
		orderBy: "t.real_property_transfer_id, i.improvement_id",
	},
	{
		name: "sale_codes", format: Parquet,
		columns: []column{
			col("sale_id", typeString, "t.public_id::text"),
			col("transfer_code_id", typeString, "c.public_id::text"),
		},
		from: `core.real_property_transfer_code_assignments ca
			JOIN pg_temp.dataset_sales s USING (real_property_transfer_id)
			JOIN core.real_property_transfers t USING (real_property_transfer_id)
			JOIN core.real_property_transfer_codes c USING (real_property_transfer_code_id)
			GROUP BY t.real_property_transfer_id, c.real_property_transfer_code_id`,
		orderBy: "t.real_property_transfer_id, c.real_property_transfer_code_id",
	},
	{
		name: "parcel_values", format: Parquet, valuation: true,
		columns: []column{
			col("parcel_id", typeString, "p.public_id::text"),
			col("market_value", typeMoney, "pv.market_value"),
			col("assessed_value", typeMoney, "pv.assessed_value"),
		},
		from: `core.parcel_valuations pv
			JOIN core.valuations v ON v.valuation_id = pv.valuation_id
			JOIN pg_temp.dataset_parcels USING (parcel_id)
			JOIN core.parcels p ON p.parcel_id = pv.parcel_id
			WHERE v.public_id = @valuation_id::uuid AND pv.legal_valid_range @> @legal_as_of::timestamptz`,
		orderBy: "pv.parcel_id",
	},
	{
		name: "improvement_values", format: Parquet, valuation: true,
		columns: []column{
			col("improvement_id", typeString, "i.public_id::text"),
			col("market_value", typeMoney, "iv.market_value"),
			col("assessed_value", typeMoney, "iv.assessed_value"),
		},
		from: `core.improvement_valuations iv
			JOIN core.valuations v ON v.valuation_id = iv.valuation_id
			JOIN pg_temp.dataset_improvements USING (improvement_id)
			JOIN core.improvements i ON i.improvement_id = iv.improvement_id
			WHERE v.public_id = @valuation_id::uuid AND iv.legal_valid_range @> @legal_as_of::timestamptz`,
		orderBy: "iv.improvement_id",
	},
	{
		name: "land_uses", format: Parquet,
		columns: []column{
			col("land_use_id", typeString, "lu.public_id::text"),
			nullable("land_use_type_id", typeString, "lt.public_id::text"),
			nullable("code", typeString, "lu.code"),
			col("name", typeString, "lu.name"),
		},
		from: `core.land_uses lu
			LEFT JOIN core.land_use_types lt ON lt.land_use_type_id = lu.land_use_type_id
			WHERE lu.land_use_id IN (` + usedLandUses + `)`,
		orderBy: "lu.land_use_id",
	},
	{
		name: "land_use_types", format: Parquet,
		columns: []column{
			col("land_use_type_id", typeString, "lt.public_id::text"),
			nullable("code", typeString, "lt.code"),
			col("name", typeString, "lt.name"),
		},
		from: `core.land_use_types lt
			WHERE lt.land_use_type_id IN (SELECT lu.land_use_type_id FROM core.land_uses lu
				WHERE lu.land_use_id IN (` + usedLandUses + `))`,
		orderBy: "lt.land_use_type_id",
	},
	{
		name: "improvement_types", format: Parquet,
		columns: []column{
			col("improvement_type_id", typeString, "it.public_id::text"),
			nullable("code", typeString, "it.code"),
			col("name", typeString, "it.name"),
		},
		from: `core.improvement_types it
			WHERE it.improvement_type_id IN (SELECT ia.improvement_type_id FROM core.improvement_attributes ia
				JOIN pg_temp.dataset_improvement_attributes USING (improvement_attribute_id))`,
		orderBy: "it.improvement_type_id",
	},
	{
		name: "improvement_conditions", format: Parquet,
		columns: []column{
			col("improvement_condition_id", typeString, "ic.public_id::text"),
			nullable("legacy_id", typeString, "ic.legacy_id"),
			col("name", typeString, "ica.name"),
			col("depreciation_modifier", typeModifier, "ica.depreciation_modifier"),
		},
		from: `core.improvement_condition_attributes ica
			JOIN pg_temp.dataset_conditions USING (improvement_condition_attribute_id)
			JOIN core.improvement_conditions ic ON ic.improvement_condition_id = ica.improvement_condition_id`,
		orderBy: "ic.improvement_condition_id",
	},
	{
		name: "improvement_qualities", format: Parquet,
		columns: []column{
			col("improvement_quality_id", typeString, "iq.public_id::text"),
			nullable("legacy_id", typeString, "iq.legacy_id"),
			col("name", typeString, "iqa.name"),
			col("quality_adjustment_modifier", typeDouble, "iqa.quality_adjustment_modifier"),
		},
		from: `core.improvement_quality_attributes iqa
			JOIN pg_temp.dataset_qualities USING (improvement_quality_attribute_id)
			JOIN core.improvement_qualities iq ON iq.improvement_quality_id = iqa.improvement_quality_id`,
		orderBy: "iq.improvement_quality_id",
	},
	{
		name: "neighborhoods", format: Parquet,
		columns: []column{
			col("neighborhood_id", typeString, "n.public_id::text"),
			col("neighborhood_definition_id", typeString, "nd.public_id::text"),
			nullable("legacy_id", typeString, "n.legacy_id"),
			col("name", typeString, "n.name"),
		},
		from: `core.neighborhoods n
			JOIN core.neighborhood_definitions nd ON nd.neighborhood_definition_id = n.neighborhood_definition_id
			WHERE n.neighborhood_id IN (` + usedNeighborhoods + `)`,
		orderBy: "n.neighborhood_id",
	},
	{
		name: "neighborhood_definitions", format: Parquet,
		columns: []column{
			col("neighborhood_definition_id", typeString, "nd.public_id::text"),
			nullable("legacy_id", typeString, "nd.legacy_id"),
			col("name", typeString, "nd.name"),
		},
		from: `core.neighborhood_definitions nd
			WHERE nd.neighborhood_definition_id IN (SELECT n.neighborhood_definition_id FROM core.neighborhoods n
				WHERE n.neighborhood_id IN (` + usedNeighborhoods + `))`,
		orderBy: "nd.neighborhood_definition_id",
	},
	{
		name: "transfer_codes", format: Parquet,
		columns: []column{
			col("transfer_code_id", typeString, "c.public_id::text"),
			nullable("transfer_code_type_id", typeString, "ct.public_id::text"),
			nullable("legacy_id", typeString, "c.legacy_id"),
			col("name", typeString, "c.name"),
			nullable("description", typeString, "c.description"),
		},
		from: `core.real_property_transfer_codes c
			LEFT JOIN core.real_property_transfer_code_types ct
				ON ct.real_property_transfer_code_type_id = c.real_property_transfer_code_type_id
			WHERE c.real_property_transfer_code_id IN (` + usedTransferCodes + `)`,
		orderBy: "c.real_property_transfer_code_id",
	},
	{
		name: "transfer_code_types", format: Parquet,
		columns: []column{
			col("transfer_code_type_id", typeString, "ct.public_id::text"),
			nullable("legacy_id", typeString, "ct.legacy_id"),
			col("name", typeString, "ct.name"),
			nullable("description", typeString, "ct.description"),
		},
		from: `core.real_property_transfer_code_types ct
			WHERE ct.real_property_transfer_code_type_id IN (
				SELECT c.real_property_transfer_code_type_id FROM core.real_property_transfer_codes c
				WHERE c.real_property_transfer_code_id IN (` + usedTransferCodes + `))`,
		orderBy: "ct.real_property_transfer_code_type_id",
	},
	{
		name: "addresses", format: Parquet,
		columns: []column{
			col("address_id", typeString, "a.public_id::text"),
			col("formatted_address", typeString, "aa.formatted_address"),
			nullable("locality", typeString, "aa.locality"),
			nullable("postal_code", typeString, "aa.postal_code"),
			nullable("administrative_area_code", typeString, "ar.code::text"),
			nullable("country_code", typeString, "c.code::text"),
			nullable("longitude", typeDouble, "extensions.ST_X(aa.coordinates)"),
			nullable("latitude", typeDouble, "extensions.ST_Y(aa.coordinates)"),
		},
		from: `core.address_attributes aa
			JOIN pg_temp.dataset_addresses USING (address_attribute_id)
			JOIN core.addresses a ON a.address_id = aa.address_id
			LEFT JOIN core.administrative_areas ar ON ar.administrative_area_id = aa.administrative_area_id
			LEFT JOIN core.countries c ON c.country_id = aa.country_id`,
		orderBy: "a.address_id",
	},
}

// ManifestName is the manifest's file name, without its extension.
const ManifestName = "manifest"

// geometryColumn is the GeoParquet files' primary column.
const geometryColumn = "geometry"

// FileNames returns the name of every file the exporter can write, in the
// order it writes them, the manifest last.
func FileNames() []string {
	names := make([]string, 0, len(files)+1)
	for _, f := range files {
		names = append(names, f.name)
	}
	return append(names, ManifestName)
}

##############################
### Extensions
##############################
schema "public" {
  comment = "default postgres schema (locked down)"
}

schema "core" {
  comment = "schema for relational data and audit"
}

schema "geo" {
  comment = "schema for heavy spatial data"
}

schema "extensions" {
  comment = "schema for isolated extensions"
}

// Not core: core keeps only the shared core, and its tables are bitemporal
// with history twins, which operations aren't. A schema of its own also keeps
// job-runner's grants small (docs/archive/batch-jobs/spec.md, Decisions: Schema).
schema "jobs" {
  comment = "schema for the batch job queue"
}

// The first module schema outside core: the module's own records and file
// catalogs, with no foreign keys into core (docs/archive/modeling-datasets/spec.md,
// Decisions: Where the tables live).
schema "real_property_assessment" {
  comment = "schema for the real property assessment module"
}

extension "postgis" {
  schema = schema.extensions

  version = "3.6.4"
}

extension "btree_gist" {
  schema = schema.extensions

  version = "1.7"
}

extension "pgcrypto" {
  schema = schema.extensions

  version = "1.4"
}

// Trigram matching for address search (docs/archive/parcel-search/spec.md).
extension "pg_trgm" {
  schema = schema.extensions

  version = "1.6"
}

##############################
### System Settings
##############################
table "system_settings" {
  schema = schema.core

  column "system_setting_id" {
    type    = int
    null    = false
    default = 1
  }

  column "base_currency" {
    type    = char(3)
    null    = false
    default = "USD"
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.system_setting_id]
  }

  check "enforce_single_row" {
    expr = "system_setting_id = 1"
  }
}

table "system_settings_history" {
  schema = schema.core

  column "system_setting_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "system_setting_id" {
    type = int
    null = false
  }

  column "base_currency" {
    type = char(3)
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.system_setting_history_id]
  }
}

##############################
### Parcels
##############################

// Domain Anchor
table "parcels" {
  schema = schema.core

  column "parcel_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
    default = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_id]
  }

  index "idx_parcels_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_parcels_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  check "chk_voided_logic" {
    expr = "(is_voided = false AND voided_at IS NULL) OR (is_voided = true AND voided_at IS NOT NULL)"
  }
}

table "parcels_history" {
  schema = schema.core

  column "parcel_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type = boolean
    null = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_history_id]
  }

  index "idx_parcels_history_parcel_id" {
    columns = [column.parcel_id]
  }
}

// Geometry
table "parcel_geometry" {
  schema = schema.geo

  column "parcel_geometry_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "feature_id" {
    type = bigint
    null = false

    default = sql("geo.generate_secure_mvt_id()")
  }

  column "geom_web" {
    type = sql("extensions.geometry(MultiPolygon, 4326)")
    null = false
  }

  column "geom_legal" {
    type = sql("extensions.geometry(MultiPolygon)")
    null = true
  }

  column "local_srid" {
    type = int
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_geometry_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_geometry_parcel_id" {
    columns = [column.parcel_id]
  }

  index "idx_parcel_geometry_feature_id" {
    columns = [column.feature_id]
  }

  index "idx_geom_web_parcel_geometry" {
    type = GIST

    on {
      column = column.geom_web
    }
  }

  exclude "no_overlapping_parcel_geometry" {
    type = GIST
    on {
      column = column.parcel_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }

  exclude "no_overlapping_feature_id" {
    type = GIST
    on {
      column = column.feature_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "parcel_geometry_history" {
  schema = schema.geo

  column "parcel_geometry_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_geometry_id" {
    type = bigint
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "feature_id" {
    type = bigint
    null = false

    default = sql("geo.generate_secure_mvt_id()")
  }

  column "geom_web" {
    type = sql("extensions.geometry(MultiPolygon, 4326)")
    null = false
  }

  column "geom_legal" {
    type = sql("extensions.geometry(MultiPolygon)")
    null = true
  }

  column "local_srid" {
    type = int
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_geometry_history_id]
  }

  index "idx_parcel_geometry_history_parcel_geometry_id" {
    columns = [column.parcel_geometry_id]
  }

  index "idx_parcel_geometry_history_parcel_id" {
    columns = [column.parcel_id]
  }

  index "idx_parcel_geometry_history_feature_id" {
    columns = [column.feature_id]
  }
}

// Attributes
table "parcel_attributes" {
  schema = schema.core

  column "parcel_attribute_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "address_id" {
    type = bigint
    null = false
  }

  column "land_use_id" {
    type = bigint
    null = false
  }

  column "land_area_sq_m" {
    type = double_precision
    null = true
  }

  column "frontage_m" {
    type = double_precision
    null = true
  }

  column "depth_m" {
    type = double_precision
    null = true
  }

  column "properties" {
    type = jsonb
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_attribute_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_attributes_parcel_id" {
    columns = [column.parcel_id]
  }

  foreign_key "fk_address_id" {
    columns     = [column.address_id]
    ref_columns = [table.addresses.column.address_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_attributes_address_id" {
    columns = [column.address_id]
  }

  foreign_key "fk_land_use_id" {
    columns     = [column.land_use_id]
    ref_columns = [table.land_uses.column.land_use_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_attributes_land_use_id" {
    columns = [column.land_use_id]
  }

  exclude "no_overlapping_parcel_attributes" {
    type = GIST
    on {
      column = column.parcel_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }

  check "properties_size_limit" {
    expr = "pg_column_size(properties) <= 5000"
  }
}

table "parcel_attributes_history" {
  schema = schema.core

  column "parcel_attribute_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_attribute_id" {
    type = bigint
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "address_id" {
    type = bigint
    null = false
  }

  column "land_area_sq_m" {
    type = double_precision
    null = true
  }

  column "frontage_m" {
    type = double_precision
    null = true
  }

  column "depth_m" {
    type = double_precision
    null = true
  }

  column "land_use_id" {
    type = bigint
    null = false
  }

  column "properties" {
    type = jsonb
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_attribute_history_id]
  }

  index "idx_parcel_attributes_history_parcel_attribute_id" {
    columns = [column.parcel_attribute_id]
  }

  index "idx_parcel_attributes_history_parcel_id" {
    columns = [column.parcel_id]
  }
}

// Parties
table "parcel_parties" {
  schema = schema.core

  column "parcel_party_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "ownership_share" {
    type = numeric(5, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_party_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_parties_parcel_id" {
    columns = [column.parcel_id]
  }

  foreign_key "fk_party_id" {
    columns     = [column.party_id]
    ref_columns = [table.parties.column.party_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_parties_party_id" {
    columns = [column.party_id]
  }

  exclude "no_overlapping_parcel_parties" {
    type = GIST
    on {
      column = column.parcel_id
      op     = "="
    }
    on {
      column = column.party_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }

  check "valid_parcel_ownership" {
    expr = "ownership_share > 0 AND ownership_share <= 1.0000"
  }
}

table "parcel_parties_history" {
  schema = schema.core

  column "parcel_party_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_party_id" {
    type = bigint
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "ownership_share" {
    type = numeric(5, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_party_history_id]
  }

  index "idx_parcel_parties_history_parcel_party_id" {
    columns = [column.parcel_party_id]
  }

  index "idx_parcel_parties_history_parcel_id" {
    columns = [column.parcel_id]
  }

  index "idx_parcel_parties_history_party_id" {
    columns = [column.party_id]
  }
}

// Affordances
table "parcel_affordances" {
  schema = schema.core

  column "parcel_affordance_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "zoning_id" {
    type = bigint
    null = true
  }

  column "affordance_type_id" {
    type = bigint
    null = false
  }

  column "source" {
    type = text
    null = true
  }

  column "precedence_rank" {
    type    = int
    null    = false
    default = 100
  }

  column "max_far" {
    type = numeric(6, 2)
    null = true
  }

  column "min_lot_size_sq_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_height_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_dwelling_units_per_hectare" {
    type = numeric(6, 2)
    null = true
  }

  column "max_lot_coverage_pct" {
    type = numeric(5, 4)
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_affordance_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  foreign_key "fk_zoning_id" {
    columns     = [column.zoning_id]
    ref_columns = [table.zoning.column.zoning_id]
    on_delete   = RESTRICT
  }

  foreign_key "fk_affordance_type_id" {
    columns     = [column.affordance_type_id]
    ref_columns = [table.affordance_types.column.affordance_type_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_affordances_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_parcel_affordances_parcel_id" {
    columns = [column.parcel_id]
  }

  exclude "no_overlapping_zoning_affordance" {
    type = GIST
    on {
      column = column.parcel_id
      op     = "="
    }
    on {
      column = column.zoning_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }

    # Ensure this check only applies to affordances based
    # on zoning, as otherwise there will be unpredictable
    # NULL = NULL behavior on the zoning ID check
    where = "(zoning_id IS NOT NULL)"
  }

  check "valid_max_lot_coverage" {
    expr = "max_lot_coverage_pct > 0 AND max_lot_coverage_pct <= 1.0000"
  }
}

table "parcel_affordances_history" {
  schema = schema.core

  column "parcel_affordance_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_affordance_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "zoning_id" {
    type = bigint
    null = true
  }

  column "affordance_type_id" {
    type = bigint
    null = false
  }

  column "source" {
    type = text
    null = true
  }

  column "precedence_rank" {
    type = int
    null = false
  }

  column "max_far" {
    type = numeric(6, 2)
    null = true
  }

  column "min_lot_size_sq_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_height_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_dwelling_units_per_hectare" {
    type = numeric(6, 2)
    null = true
  }

  column "max_lot_coverage_pct" {
    type = numeric(5, 4)
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_affordance_history_id]
  }

  index "idx_parcel_affordances_history_parcel_affordance_id" {
    columns = [column.parcel_affordance_id]
  }

  index "idx_parcel_affordances_history_parcel_id" {
    columns = [column.parcel_id]
  }
}

table "parcel_neighborhoods" {
  schema = schema.core

  column "parcel_neighborhood_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "neighborhood_id" {
    type = bigint
    null = false
  }

  # A copy of the neighborhood's definition, kept true by
  # fk_neighborhood_id. The exclusion constraint needs it on this table
  # (docs/neighborhood-writes/spec.md, Decisions).
  column "neighborhood_definition_id" {
    type = bigint
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_neighborhood_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_neighborhoods_parcel_id" {
    columns = [column.parcel_id]
  }

  # The neighborhood must belong to the row's definition.
  foreign_key "fk_neighborhood_id" {
    columns     = [column.neighborhood_id, column.neighborhood_definition_id]
    ref_columns = [table.neighborhoods.column.neighborhood_id, table.neighborhoods.column.neighborhood_definition_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_neighborhoods_neighborhood_id" {
    columns = [column.neighborhood_id]
  }

  foreign_key "fk_neighborhood_definition_id" {
    columns     = [column.neighborhood_definition_id]
    ref_columns = [table.neighborhood_definitions.column.neighborhood_definition_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_neighborhoods_definition_id" {
    columns = [column.neighborhood_definition_id]
  }

  # One neighborhood per parcel and definition at a time.
  exclude "no_overlapping_parcel_neighborhoods" {
    type = GIST
    on {
      column = column.parcel_id
      op     = "="
    }
    on {
      column = column.neighborhood_definition_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "parcel_neighborhoods_history" {
  schema = schema.core

  column "parcel_neighborhood_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_neighborhood_id" {
    type = bigint
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "neighborhood_id" {
    type = bigint
    null = false
  }

  column "neighborhood_definition_id" {
    type = bigint
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_neighborhood_history_id]
  }

  index "idx_parcel_neighborhoods_history_parcel_neighborhood_id" {
    columns = [column.parcel_neighborhood_id]
  }

  index "idx_parcel_neighborhoods_history_parcel_id" {
    columns = [column.parcel_id]
  }

  index "idx_parcel_neighborhoods_history_neighborhood_id" {
    columns = [column.neighborhood_id]
  }

  index "idx_parcel_neighborhoods_history_definition_id" {
    columns = [column.neighborhood_definition_id]
  }
}

##############################
### Improvements
##############################

// Domain Anchor
table "improvements" {
  schema = schema.core

  column "improvement_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
    default = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  primary_key {
    columns = [column.improvement_id]
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  index "idx_improvements_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_improvements_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  check "chk_voided_logic" {
    expr = "(is_voided = false AND voided_at IS NULL) OR (is_voided = true AND voided_at IS NOT NULL)"
  }
}

table "improvements_history" {
  schema = schema.core

  column "improvement_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type = boolean
    null = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_history_id]
  }

  index "idx_improvements_history_improvement_id" {
    columns = [column.improvement_id]
  }
}

// Geometry
table "improvement_geometry" {
  schema = schema.geo

  column "improvement_geometry_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "geom_web" {
    type = sql("extensions.geometry(MultiPolygonZ, 4326)")
    null = false
  }

  column "geom_legal" {
    type = sql("extensions.geometry(MultiPolygonZ)")
    null = true
  }

  column "local_horizontal_srid" {
    type = int
    null = true
  }

  column "local_vertical_datum" {
    type = text
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_geometry_id]
  }

  foreign_key "fk_improvement_id" {
    columns     = [column.improvement_id]
    ref_columns = [table.improvements.column.improvement_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_geometry_improvement_id" {
    columns = [column.improvement_id]
  }

  index "idx_geom_web_improvement_geometry" {
    type = GIST

    on {
      column = column.geom_web
    }
  }

  exclude "no_overlapping_improvement_geometry" {
    type = GIST
    on {
      column = column.improvement_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "improvement_geometry_history" {
  schema = schema.geo

  column "improvement_geometry_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_geometry_id" {
    type = bigint
    null = false
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "geom_web" {
    type = sql("extensions.geometry(MultiPolygonZ, 4326)")
    null = false
  }

  column "geom_legal" {
    type = sql("extensions.geometry(MultiPolygonZ)")
    null = true
  }

  column "local_horizontal_srid" {
    type = int
    null = true
  }

  column "local_vertical_datum" {
    type = text
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_geometry_history_id]
  }

  index "idx_improvement_geometry_history_improvement_geometry_id" {
    columns = [column.improvement_geometry_id]
  }

  index "idx_improvement_geometry_history_improvement_id" {
    columns = [column.improvement_id]
  }
}

// Attributes
table "improvement_attributes" {
  schema = schema.core

  column "improvement_attribute_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "address_id" {
    type = bigint
    null = false
  }

  column "improvement_type_id" {
    type = bigint
    null = false
  }

  column "improvement_condition_id" {
    type = bigint
    null = true
  }

  column "improvement_quality_id" {
    type = bigint
    null = true
  }

  column "area_sq_m" {
    type = double_precision
    null = true
  }

  column "full_bathrooms" {
    type = int
    null = true
  }

  # Null where the source doesn't record half baths (docs/archive/full-half-bathrooms/spec.md).
  column "half_bathrooms" {
    type = int
    null = true
  }

  column "bedrooms" {
    type = int
    null = true
  }

  column "year_built" {
    type = int
    null = true
  }

  column "effective_year_built" {
    type = int
    null = true
  }

  column "depreciation_modifier_override" {
    type = numeric(5, 4)
    null = true
  }

  column "quality_adjustment_modifier_override" {
    type = double_precision
    null = true
  }

  column "units" {
    type = int
    null = true
  }

  column "properties" {
    type = jsonb
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_attribute_id]
  }

  foreign_key "fk_improvement_id" {
    columns     = [column.improvement_id]
    ref_columns = [table.improvements.column.improvement_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_attributes_improvement_id" {
    columns = [column.improvement_id]
  }

  foreign_key "fk_address_id" {
    columns     = [column.address_id]
    ref_columns = [table.addresses.column.address_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_attributes_address_id" {
    columns = [column.address_id]
  }

  foreign_key "fk_improvement_type_id" {
    columns     = [column.improvement_type_id]
    ref_columns = [table.improvement_types.column.improvement_type_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_attributes_improvement_type_id" {
    columns = [column.improvement_type_id]
  }

  foreign_key "fk_improvement_condition_id" {
    columns     = [column.improvement_condition_id]
    ref_columns = [table.improvement_conditions.column.improvement_condition_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_attributes_improvement_condition_id" {
    columns = [column.improvement_condition_id]
  }

  foreign_key "fk_improvement_quality_id" {
    columns     = [column.improvement_quality_id]
    ref_columns = [table.improvement_qualities.column.improvement_quality_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_attributes_improvement_quality_id" {
    columns = [column.improvement_quality_id]
  }

  exclude "no_overlapping_improvement_attributes" {
    type = GIST
    on {
      column = column.improvement_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }

  check "properties_size_limit" {
    expr = "pg_column_size(properties) <= 5000"
  }

  check "chk_improvement_attributes_full_bathrooms" {
    expr = "full_bathrooms IS NULL OR full_bathrooms >= 0"
  }

  check "chk_improvement_attributes_half_bathrooms" {
    expr = "half_bathrooms IS NULL OR half_bathrooms >= 0"
  }
}

table "improvement_attributes_history" {
  schema = schema.core

  column "improvement_attribute_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_attribute_id" {
    type = bigint
    null = false
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "address_id" {
    type = bigint
    null = false
  }

  column "improvement_type_id" {
    type = bigint
    null = false
  }

  column "improvement_condition_id" {
    type = bigint
    null = true
  }

  column "improvement_quality_id" {
    type = bigint
    null = true
  }

  column "area_sq_m" {
    type = double_precision
    null = true
  }

  column "full_bathrooms" {
    type = int
    null = true
  }

  # Null where the source doesn't record half baths (docs/archive/full-half-bathrooms/spec.md).
  column "half_bathrooms" {
    type = int
    null = true
  }

  column "bedrooms" {
    type = int
    null = true
  }

  column "year_built" {
    type = int
    null = true
  }

  column "effective_year_built" {
    type = int
    null = true
  }

  column "depreciation_modifier_override" {
    type = numeric(5, 4)
    null = true
  }

  column "quality_adjustment_modifier_override" {
    type = double_precision
    null = true
  }

  column "units" {
    type = int
    null = true
  }

  column "properties" {
    type = jsonb
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_attribute_history_id]
  }

  index "idx_improvement_attributes_history_improvement_attribute_id" {
    columns = [column.improvement_attribute_id]
  }

  index "idx_improvement_attributes_history_improvement_id" {
    columns = [column.improvement_id]
  }
}

// Parties
table "improvement_parties" {
  schema = schema.core

  column "improvement_party_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "ownership_share" {
    type = numeric(5, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_party_id]
  }

  foreign_key "fk_improvement_id" {
    columns     = [column.improvement_id]
    ref_columns = [table.improvements.column.improvement_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_parties_improvement_id" {
    columns = [column.improvement_id]
  }

  foreign_key "fk_party_id" {
    columns     = [column.party_id]
    ref_columns = [table.parties.column.party_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_parties_party_id" {
    columns = [column.party_id]
  }

  exclude "no_overlapping_improvement_parties" {
    type = GIST
    on {
      column = column.improvement_id
      op     = "="
    }
    on {
      column = column.party_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }

  check "valid_improvement_ownership" {
    expr = "ownership_share > 0 AND ownership_share <= 1.0000"
  }
}

table "improvement_parties_history" {
  schema = schema.core

  column "improvement_party_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_party_id" {
    type = bigint
    null = false
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "ownership_share" {
    type = numeric(5, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_party_history_id]
  }

  index "idx_improvement_parties_history_improvement_party_id" {
    columns = [column.improvement_party_id]
  }

  index "idx_improvement_parties_history_improvement_id" {
    columns = [column.improvement_id]
  }

  index "idx_improvement_parties_history_party_id" {
    columns = [column.party_id]
  }
}

##############################
### Improvement Conditions
##############################

// Domain Anchor
table "improvement_conditions" {
  schema = schema.core

  column "improvement_condition_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
    default = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_condition_id]
  }

  index "idx_improvement_conditions_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_improvement_conditions_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  check "chk_voided_logic" {
    expr = "(is_voided = false AND voided_at IS NULL) OR (is_voided = true AND voided_at IS NOT NULL)"
  }
}

table "improvement_conditions_history" {
  schema = schema.core

  column "improvement_condition_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_condition_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type = boolean
    null = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_condition_history_id]
  }

  index "idx_improvement_condition_history_improvement_condition_id" {
    columns = [column.improvement_condition_id]
  }
}

// Attributes
table "improvement_condition_attributes" {
  schema = schema.core

  column "improvement_condition_attribute_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_condition_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "depreciation_modifier" {
    type = numeric(5, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_condition_attribute_id]
  }

  foreign_key "fk_improvement_condition_id" {
    columns     = [column.improvement_condition_id]
    ref_columns = [table.improvement_conditions.column.improvement_condition_id]
    on_delete   = RESTRICT
  }

  exclude "no_overlapping_improvement_conditions" {
    type = GIST
    on {
      column = column.improvement_condition_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "improvement_condition_attributes_history" {
  schema = schema.core

  column "improvement_condition_attribute_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_condition_attribute_id" {
    type = bigint
    null = false
  }

  column "improvement_condition_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "depreciation_modifier" {
    type = numeric(5, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_condition_attribute_history_id]
  }

  index "idx_impr_cond_attr_history_impr_cond_attr_id" {
    columns = [column.improvement_condition_attribute_id]
  }

  index "idx_impr_cond_attr_history_impr_cond_id" {
    columns = [column.improvement_condition_id]
  }

}

##############################
### Improvement Qualities
##############################

// Domain Anchor
table "improvement_qualities" {
  schema = schema.core

  column "improvement_quality_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
    default = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_quality_id]
  }

  index "idx_improvement_qualities_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_improvement_qualities_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  check "chk_voided_logic" {
    expr = "(is_voided = false AND voided_at IS NULL) OR (is_voided = true AND voided_at IS NOT NULL)"
  }
}

table "improvement_qualities_history" {
  schema = schema.core

  column "improvement_quality_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_quality_id" {
    type = bigint
    null = false
  }
  column "public_id" {
    type    = uuid
    null    = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_quality_history_id]
  }

  index "idx_improvement_qualities_history_improvement_quality_id" {
    columns = [column.improvement_quality_id]
  }
}

// Attributes
table "improvement_quality_attributes" {
  schema = schema.core

  column "improvement_quality_attribute_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_quality_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "quality_adjustment_modifier" {
    type = double_precision
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_quality_attribute_id]
  }

  foreign_key "fk_improvement_quality_id" {
    columns     = [column.improvement_quality_id]
    ref_columns = [table.improvement_qualities.column.improvement_quality_id]
    on_delete   = RESTRICT
  }

  exclude "no_overlapping_improvement_qualities" {
    type = GIST
    on {
      column = column.improvement_quality_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "improvement_quality_attributes_history" {
  schema = schema.core

  column "improvement_quality_attribute_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_quality_attribute_id" {
    type = bigint
    null = false
  }

  column "improvement_quality_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "quality_adjustment_modifier" {
    type = double_precision
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_quality_attribute_history_id]
  }

  index "idx_impr_qual_attr_history_impr_qual_attr_id" {
    columns = [column.improvement_quality_attribute_id]
  }

  index "idx_impr_qual_attr_history_impr_qual_id" {
    columns = [column.improvement_quality_id]
  }

}

##############################
### Parcel Improvements
##############################

table "parcel_improvements" {
  schema = schema.core

  column "parcel_improvement_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "is_primary" {
    type = boolean
    null = false

    default = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_improvement_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_improvements_parcel_id" {
    columns = [column.parcel_id]
  }

  foreign_key "fk_improvement_id" {
    columns     = [column.improvement_id]
    ref_columns = [table.improvements.column.improvement_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_improvements_improvement_id" {
    columns = [column.improvement_id]
  }

  exclude "no_overlapping_primary_improvements" {
    type = GIST
    on {
      column = column.parcel_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
    where = "(is_primary = true)"
  }

  exclude "no_overlapping_improvements" {
    type = GIST
    on {
      column = column.improvement_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "parcel_improvements_history" {
  schema = schema.core

  column "parcel_improvement_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_improvement_id" {
    type = bigint
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "is_primary" {
    type = boolean
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_improvement_history_id]
  }

  index "idx_parcel_improvements_history_parcel_improvement_id" {
    columns = [column.parcel_improvement_id]
  }

  index "idx_parcel_improvements_history_parcel_id" {
    columns = [column.parcel_id]
  }

  index "idx_parcel_improvements_history_improvement_id" {
    columns = [column.improvement_id]
  }
}

##############################
### Zoning
##############################

// Domain Anchor
table "zoning" {
  schema = schema.core

  column "zoning_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
    default = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.zoning_id]
  }

  index "idx_zoning_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_zoning_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  check "chk_voided_logic" {
    expr = "(is_voided = false AND voided_at IS NULL) OR (is_voided = true AND voided_at IS NOT NULL)"
  }
}

table "zoning_history" {
  schema = schema.core

  column "zoning_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "zoning_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type = boolean
    null = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.zoning_history_id]
  }

  index "idx_zoning_history_zoning_id" {
    columns = [column.zoning_id]
  }
}

// Attributes
table "zoning_attributes" {
  schema = schema.core

  column "zoning_attribute_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "zoning_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "code" {
    type = text
    null = false
  }

  column "max_far" {
    type = numeric(6, 2)
    null = true
  }

  column "min_lot_size_sq_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_height_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_dwelling_units_per_hectare" {
    type = numeric(6, 2)
    null = true
  }

  column "max_lot_coverage_pct" {
    type = numeric(5, 4)
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.zoning_attribute_id]
  }

  foreign_key "fk_zoning_id" {
    columns     = [column.zoning_id]
    ref_columns = [table.zoning.column.zoning_id]
    on_delete   = RESTRICT
  }

  index "idx_zoning_attributes_zoning_id" {
    columns = [column.zoning_id]
  }

  exclude "no_overlapping_zoning_attributes" {
    type = GIST
    on {
      column = column.zoning_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }

  check "valid_max_lot_coverage" {
    expr = "max_lot_coverage_pct > 0 AND max_lot_coverage_pct <= 1.0000"
  }
}

table "zoning_attributes_history" {
  schema = schema.core

  column "zoning_attribute_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "zoning_attribute_id" {
    type = bigint
    null = false
  }

  column "zoning_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "code" {
    type = text
    null = false
  }

  column "max_far" {
    type = numeric(6, 2)
    null = true
  }

  column "min_lot_size_sq_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_height_m" {
    type = numeric(6, 2)
    null = true
  }

  column "max_dwelling_units_per_hectare" {
    type = numeric(6, 2)
    null = true
  }

  column "max_lot_coverage_pct" {
    type = numeric(5, 4)
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.zoning_attribute_history_id]
  }

  index "idx_zoning_attributes_history_zoning_attribute_id" {
    columns = [column.zoning_attribute_id]
  }

  index "idx_zoning_attributes_history_zoning_id" {
    columns = [column.zoning_id]
  }
}

##############################
### Parties
##############################

// Domain Anchor
table "parties" {
  schema = schema.core

  column "party_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
    default = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.party_id]
  }

  index "idx_parties_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_parties_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  check "chk_voided_logic" {
    expr = "(is_voided = false AND voided_at IS NULL) OR (is_voided = true AND voided_at IS NOT NULL)"
  }
}

table "parties_history" {
  schema = schema.core

  column "party_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type = boolean
    null = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.party_history_id]
  }

  index "idx_parties_history_party_id" {
    columns = [column.party_id]
  }
}

// Attributes
table "party_attributes" {
  schema = schema.core

  column "party_attribute_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  // The mailing address. Null when it's unknown (docs/party-writes/spec.md).
  column "address_id" {
    type = bigint
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.party_attribute_id]
  }

  foreign_key "fk_party_id" {
    columns     = [column.party_id]
    ref_columns = [table.parties.column.party_id]
    on_delete   = RESTRICT
  }

  index "idx_party_attributes_party_id" {
    columns = [column.party_id]
  }

  foreign_key "fk_address_id" {
    columns     = [column.address_id]
    ref_columns = [table.addresses.column.address_id]
    on_delete   = RESTRICT
  }

  index "idx_party_attributes_address_id" {
    columns = [column.address_id]
  }

  exclude "no_overlapping_party_attributes" {
    type = GIST
    on {
      column = column.party_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "party_attributes_history" {
  schema = schema.core

  column "party_attribute_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "party_attribute_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "address_id" {
    type = bigint
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.party_attribute_history_id]
  }

  index "idx_party_attributes_history_party_attribute_id" {
    columns = [column.party_attribute_id]
  }

  index "idx_party_attributes_history_party_id" {
    columns = [column.party_id]
  }
}

##############################
### Addresses
##############################

// Domain Anchor
table "addresses" {
  schema = schema.core

  column "address_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type    = boolean
    null    = false
    default = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.address_id]
  }

  index "idx_addresses_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_addresses_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  check "chk_voided_logic" {
    expr = "(is_voided = false AND voided_at IS NULL) OR (is_voided = true AND voided_at IS NOT NULL)"
  }
}

table "addresses_history" {
  schema = schema.core

  column "address_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "address_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "is_voided" {
    type = boolean
    null = false
  }

  column "voided_at" {
    type = timestamptz
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.address_history_id]
  }

  index "idx_addresses_history_address_id" {
    columns = [column.address_id]
  }
}

// Attributes
table "address_attributes" {
  schema = schema.core

  column "address_attribute_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "address_id" {
    type = bigint
    null = false
  }

  column "country_id" {
    type = bigint
    null = true
  }

  column "administrative_area_id" {
    type = bigint
    null = true
  }

  column "locality" {
    type = text
    null = true
  }

  column "sublocality" {
    type = text
    null = true
  }

  column "postal_code" {
    type = text
    null = true
  }

  column "address_line_1" {
    type = text
    null = true
  }

  column "address_line_2" {
    type = text
    null = true
  }

  column "address_line_3" {
    type = text
    null = true
  }

  column "formatted_address" {
    type = text
    null = false
  }

  column "coordinates" {
    type = sql("extensions.geometry(Point, 4326)")
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.address_attribute_id]
  }

  foreign_key "fk_address_id" {
    columns     = [column.address_id]
    ref_columns = [table.addresses.column.address_id]
    on_delete   = RESTRICT
  }

  index "idx_address_attributes_address_id" {
    columns = [column.address_id]
  }

  // Address search: trigram index on the normalised address, used by both the
  // word-similarity (<%) and substring (LIKE) conditions
  // (docs/archive/parcel-search/spec.md). It needs core.search_normalize, which Atlas
  // can't see inside expr and would create after the index, so the function
  // has its own earlier migration (docs/archive/parcel-search/plan.md, step 1.2).
  index "idx_address_attributes_formatted_address_trgm" {
    type = GIN
    on {
      expr = "core.search_normalize(formatted_address)"
      ops  = sql("extensions.gin_trgm_ops")
    }
  }

  foreign_key "fk_country_id" {
    columns     = [column.country_id]
    ref_columns = [table.countries.column.country_id]
    on_delete   = RESTRICT
  }

  foreign_key "fk_administrative_area_id" {
    columns     = [column.administrative_area_id]
    ref_columns = [table.administrative_areas.column.administrative_area_id]
    on_delete   = RESTRICT
  }

  // An address's area belongs to its country. MATCH SIMPLE skips it for an
  // address with no area, where fk_country_id still checks the country.
  // Deferrable, so a loader can correct an area's country and its addresses
  // in one transaction (docs/archive/address-area-country-constraint/spec.md).
  foreign_key "fk_country_id_administrative_area_id" {
    columns     = [column.country_id, column.administrative_area_id]
    ref_columns = [table.administrative_areas.column.country_id, table.administrative_areas.column.administrative_area_id]
    on_delete   = RESTRICT
    deferrable  = INITIALLY_IMMEDIATE
  }

  // An area belongs to a country, so an address with an area must have one
  // (docs/archive/address-area-country-constraint/spec.md).
  check "chk_address_attributes_area_needs_country" {
    expr = "administrative_area_id IS NULL OR country_id IS NOT NULL"
  }

  exclude "no_overlapping_address_attributes" {
    type = GIST
    on {
      column = column.address_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "address_attributes_history" {
  schema = schema.core

  column "address_attribute_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "address_attribute_id" {
    type = bigint
    null = false
  }

  column "address_id" {
    type = bigint
    null = false
  }

  column "country_id" {
    type = bigint
    null = true
  }

  column "administrative_area_id" {
    type = bigint
    null = true
  }

  column "locality" {
    type = text
    null = true
  }

  column "sublocality" {
    type = text
    null = true
  }

  column "postal_code" {
    type = text
    null = true
  }

  column "address_line_1" {
    type = text
    null = true
  }

  column "address_line_2" {
    type = text
    null = true
  }

  column "address_line_3" {
    type = text
    null = true
  }

  column "formatted_address" {
    type = text
    null = false
  }

  column "coordinates" {
    type = sql("extensions.geometry(Point, 4326)")
    null = true
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.address_attribute_history_id]
  }

  index "idx_address_attributes_history_address_attribute_id" {
    columns = [column.address_attribute_id]
  }

  index "idx_address_attributes_history_address_id" {
    columns = [column.address_id]
  }
}

##############################
### Real Property Transfers
##############################

# Real Property Transfers
table "real_property_transfers" {
  schema = schema.core

  column "real_property_transfer_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "transfer_timestamp" {
    type = timestamptz
    null = false
  }

  column "transfer_amount" {
    type = numeric(19, 4)
    null = true
  }

  column "deed_book" {
    type = text
    null = true
  }

  column "deed_page" {
    type = text
    null = true
  }

  column "deed_uri" {
    type = text
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_id]
  }

  index "idx_real_property_transfers_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_real_property_transfers_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }
}

table "real_property_transfers_history" {
  schema = schema.core

  column "real_property_transfer_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "real_property_transfer_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "transfer_timestamp" {
    type = timestamptz
    null = false
  }

  column "transfer_amount" {
    type = numeric(19, 4)
    null = true
  }

  column "deed_book" {
    type = text
    null = true
  }

  column "deed_page" {
    type = text
    null = true
  }

  column "deed_uri" {
    type = text
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_history_id]
  }

  index "idx_real_property_transfers_history_real_property_transfer_id" {
    columns = [column.real_property_transfer_id]
  }
}

# Linking Tables
table "real_property_transfer_party_parcels" {
  schema = schema.core

  column "real_property_transfer_party_parcel_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "real_property_transfer_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  # If false, implies they are the grantee
  column "is_grantor" {
    type = boolean
    null = false
  }

  column "transferred_share" {
    type = numeric(5, 4)
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_party_parcel_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_party_parcels_parcel_id" {
    columns = [column.parcel_id]
  }

  foreign_key "fk_real_property_transfer_id" {
    columns     = [column.real_property_transfer_id]
    ref_columns = [table.real_property_transfers.column.real_property_transfer_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_party_parcels_rpt_id" {
    columns = [column.real_property_transfer_id]
  }

  foreign_key "fk_party_id" {
    columns     = [column.party_id]
    ref_columns = [table.parties.column.party_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_party_parcels_party_id" {
    columns = [column.party_id]
  }

  check "valid_share_transfer" {
    expr = "transferred_share > 0 AND transferred_share <= 1.0000"
  }

  # Without is_grantor being included in the column, a party can only be a grantor or grantee
  # in a transfer, not both. That should cover almost every case, and if cases pop up where
  # that must be broken its time to start looking at a more robut solution for municipal clerks' offices
  index "idx_rpt_party_parcels_unique_party" {
    unique  = true
    columns = [column.parcel_id, column.real_property_transfer_id, column.party_id]
  }
}

table "real_property_transfer_party_parcels_history" {
  schema = schema.core

  column "real_property_transfer_party_parcel_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "real_property_transfer_party_parcel_id" {
    type = bigint
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "real_property_transfer_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "is_grantor" {
    type = boolean
    null = false
  }

  column "transferred_share" {
    type = numeric(5, 4)
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_party_parcel_history_id]
  }

  index "idx_rpt_party_parcels_hist_id" {
    columns = [column.real_property_transfer_party_parcel_id]
  }

  index "idx_rpt_party_parcels_hist_parcel_id" {
    columns = [column.parcel_id]
  }

  index "idx_rpt_party_parcels_hist_transfer_id" {
    columns = [column.real_property_transfer_id]
  }

  index "idx_rpt_party_parcels_hist_party_id" {
    columns = [column.party_id]
  }
}

table "real_property_transfer_party_improvements" {
  schema = schema.core

  column "real_property_transfer_party_improvement_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "real_property_transfer_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "is_grantor" {
    type = boolean
    null = false
  }

  column "transferred_share" {
    type = numeric(5, 4)
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_party_improvement_id]
  }

  foreign_key "fk_improvement_id" {
    columns     = [column.improvement_id]
    ref_columns = [table.improvements.column.improvement_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_party_improvements_improvement_id" {
    columns = [column.improvement_id]
  }

  foreign_key "fk_real_property_transfer_id" {
    columns     = [column.real_property_transfer_id]
    ref_columns = [table.real_property_transfers.column.real_property_transfer_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_party_improvements_rpt_id" {
    columns = [column.real_property_transfer_id]
  }

  foreign_key "fk_party_id" {
    columns     = [column.party_id]
    ref_columns = [table.parties.column.party_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_party_improvements_party_id" {
    columns = [column.party_id]
  }

  check "valid_share_transfer" {
    expr = "transferred_share > 0 AND transferred_share <= 1.0000"
  }

  # Without is_grantor being included in the column, a party can only be a grantor or grantee
  # in a transfer, not both. That should cover almost every case, and if cases pop up where
  # that must be broken its time to start looking at a more robust solution for clerks' offices
  index "idx_rpt_party_improvements_unique_party" {
    unique  = true
    columns = [column.improvement_id, column.real_property_transfer_id, column.party_id]
  }
}

table "real_property_transfer_party_improvements_history" {
  schema = schema.core

  column "real_property_transfer_party_improvement_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "real_property_transfer_party_improvement_id" {
    type = bigint
    null = false
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "real_property_transfer_id" {
    type = bigint
    null = false
  }

  column "party_id" {
    type = bigint
    null = false
  }

  column "is_grantor" {
    type = boolean
    null = false
  }

  column "transferred_share" {
    type = numeric(5, 4)
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_party_improvement_history_id]
  }

  index "idx_rpt_party_improvements_hist_id" {
    columns = [column.real_property_transfer_party_improvement_id]
  }

  index "idx_rpt_party_improvements_hist_improvement_id" {
    columns = [column.improvement_id]
  }

  index "idx_rpt_party_improvements_hist_transfer_id" {
    columns = [column.real_property_transfer_id]
  }

  index "idx_rpt_party_improvements_hist_party_id" {
    columns = [column.party_id]
  }
}

table "real_property_transfer_code_assignments" {
  schema = schema.core

  column "real_property_transfer_code_assignment_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "real_property_transfer_id" {
    type = bigint
    null = false
  }

  column "real_property_transfer_code_id" {
    type = bigint
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_code_assignment_id]
  }

  foreign_key "fk_real_property_transfer_id" {
    columns     = [column.real_property_transfer_id]
    ref_columns = [table.real_property_transfers.column.real_property_transfer_id]
    on_delete   = RESTRICT
  }

  foreign_key "fk_real_property_transfer_code_id" {
    columns     = [column.real_property_transfer_code_id]
    ref_columns = [table.real_property_transfer_codes.column.real_property_transfer_code_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_code_assignments_id_code_id" {
    unique  = true
    columns = [column.real_property_transfer_id, column.real_property_transfer_code_id]
  }
}

table "real_property_transfer_code_assignments_history" {
  schema = schema.core

  column "real_property_transfer_code_assignment_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "real_property_transfer_code_assignment_id" {
    type = bigint
    null = false
  }

  column "real_property_transfer_id" {
    type = bigint
    null = false
  }

  column "real_property_transfer_code_id" {
    type = bigint
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_code_assignment_history_id]
  }

  index "idx_rpt_code_assignments_hist_id" {
    columns = [column.real_property_transfer_code_assignment_id]
  }

  index "idx_rpt_code_assignments_hist_rpt_id" {
    columns = [column.real_property_transfer_id]
  }

  index "idx_rpt_code_assignments_hist_rpt_code_id" {
    columns = [column.real_property_transfer_code_id]
  }
}

# Codes/Code Types
table "real_property_transfer_codes" {
  schema = schema.core

  column "real_property_transfer_code_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "real_property_transfer_code_type_id" {
    type = bigint
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_code_id]
  }

  foreign_key "fk_rpt_code_type_id" {
    columns     = [column.real_property_transfer_code_type_id]
    ref_columns = [table.real_property_transfer_code_types.column.real_property_transfer_code_type_id]
    on_delete   = RESTRICT
  }

  index "idx_rpt_codes_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_rpt_codes_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  index "idx_rpt_codes_unique_name" {
    unique  = true
    columns = [column.real_property_transfer_code_type_id, column.name]
  }
}

table "real_property_transfer_codes_history" {
  schema = schema.core

  column "real_property_transfer_code_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "real_property_transfer_code_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "real_property_transfer_code_type_id" {
    type = bigint
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_code_history_id]
  }

  index "idx_rpt_transfer_codes_history_id" {
    columns = [column.real_property_transfer_code_id]
  }
}

table "real_property_transfer_code_types" {
  schema = schema.core

  column "real_property_transfer_code_type_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_code_type_id]
  }

  index "idx_rpt_code_types_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_rpt_code_types_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  index "idx_rpt_code_types_name" {
    unique  = true
    columns = [column.name]
  }
}

table "real_property_transfer_code_types_history" {
  schema = schema.core

  column "real_property_transfer_code_type_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "real_property_transfer_code_type_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.real_property_transfer_code_type_history_id]
  }

  index "idx_rpt_code_types_history_id" {
    columns = [column.real_property_transfer_code_type_id]
  }
}

##############################
### Valuations
##############################

table "valuations" {
  schema = schema.core

  column "valuation_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "valuation_date" {
    type = timestamptz
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.valuation_id]
  }

  index "idx_valuations_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_valuations_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

}

table "valuations_history" {
  schema = schema.core

  column "valuation_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "valuation_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "valuation_date" {
    type = timestamptz
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.valuation_history_id]
  }

  index "idx_valuations_history_valuation_id" {
    columns = [column.valuation_id]
  }
}

table "parcel_valuations" {
  schema = schema.core

  column "parcel_valuation_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "valuation_id" {
    type = bigint
    null = false
  }

  column "market_value" {
    type = numeric(19, 4)
    null = false
  }

  column "assessed_value" {
    type = numeric(19, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_valuation_id]
  }

  foreign_key "fk_parcel_id" {
    columns     = [column.parcel_id]
    ref_columns = [table.parcels.column.parcel_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_valuations_parcel_id" {
    columns = [column.parcel_id]
  }

  foreign_key "fk_valuation_id" {
    columns     = [column.valuation_id]
    ref_columns = [table.valuations.column.valuation_id]
    on_delete   = RESTRICT
  }

  index "idx_parcel_valuations_valuation_id" {
    columns = [column.valuation_id]
  }

  index "idx_parcel_valuations_parcel_id_valuation_id" {
    unique  = true
    columns = [column.parcel_id, column.valuation_id]
  }

  exclude "no_overlapping_parcel_valuations" {
    type = GIST
    on {
      column = column.parcel_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "parcel_valuations_history" {
  schema = schema.core

  column "parcel_valuation_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "parcel_valuation_id" {
    type = bigint
    null = false
  }

  column "parcel_id" {
    type = bigint
    null = false
  }

  column "valuation_id" {
    type = bigint
    null = false
  }

  column "market_value" {
    type = numeric(19, 4)
    null = false
  }

  column "assessed_value" {
    type = numeric(19, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.parcel_valuation_history_id]
  }

  index "idx_parcel_valuations_history_parcel_valuation_id" {
    columns = [column.parcel_valuation_id]
  }

  index "idx_parcel_valuations_history_parcel_id" {
    columns = [column.parcel_id]
  }

  index "idx_parcel_valuations_history_valuation_id" {
    columns = [column.valuation_id]
  }
}

table "improvement_valuations" {
  schema = schema.core

  column "improvement_valuation_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "valuation_id" {
    type = bigint
    null = false
  }

  column "market_value" {
    type = numeric(19, 4)
    null = false
  }

  column "assessed_value" {
    type = numeric(19, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_valuation_id]
  }

  foreign_key "fk_improvement_id" {
    columns     = [column.improvement_id]
    ref_columns = [table.improvements.column.improvement_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_valuations_improvement_id" {
    columns = [column.improvement_id]
  }

  foreign_key "fk_valuation_id" {
    columns     = [column.valuation_id]
    ref_columns = [table.valuations.column.valuation_id]
    on_delete   = RESTRICT
  }

  index "idx_improvement_valuations_valuation_id" {
    columns = [column.valuation_id]
  }

  index "idx_improvement_valuations_improvement_id_valuation_id" {
    unique  = true
    columns = [column.improvement_id, column.valuation_id]
  }

  exclude "no_overlapping_improvement_valuations" {
    type = GIST
    on {
      column = column.improvement_id
      op     = "="
    }
    on {
      column = column.legal_valid_range
      op     = "&&"
    }
  }
}

table "improvement_valuations_history" {
  schema = schema.core

  column "improvement_valuation_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "improvement_valuation_id" {
    type = bigint
    null = false
  }

  column "improvement_id" {
    type = bigint
    null = false
  }

  column "valuation_id" {
    type = bigint
    null = false
  }

  column "market_value" {
    type = numeric(19, 4)
    null = false
  }

  column "assessed_value" {
    type = numeric(19, 4)
    null = false
  }

  column "legal_valid_range" {
    type = tstzrange
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_valuation_history_id]
  }

  index "idx_improvement_valuations_history_improvement_valuation_id" {
    columns = [column.improvement_valuation_id]
  }

  index "idx_improvement_valuations_history_improvement_id" {
    columns = [column.improvement_id]
  }

  index "idx_improvement_valuations_history_valuation_id" {
    columns = [column.valuation_id]
  }
}

##############################
### Neighborhoods
##############################

table "neighborhood_definitions" {
  schema = schema.core

  column "neighborhood_definition_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.neighborhood_definition_id]
  }

  index "idx_neighborhood_definitions_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_neighborhood_definitions_name_unique" {
    unique = true
    on {
      expr = "core.normalize_name(name)"
    }
  }

  index "idx_neighborhood_definitions_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }
}

table "neighborhood_definitions_history" {
  schema = schema.core

  column "neighborhood_definition_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "neighborhood_definition_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.neighborhood_definition_history_id]
  }

  index "idx_neighborhood_definitions_history_neighborhood_definition_id" {
    columns = [column.neighborhood_definition_id]
  }
}

table "neighborhoods" {
  schema = schema.core

  column "neighborhood_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  # Fixed for the neighborhood's life (docs/neighborhood-writes/spec.md).
  column "neighborhood_definition_id" {
    type = bigint
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.neighborhood_id]
  }

  index "idx_neighborhoods_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_neighborhoods_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  foreign_key "fk_neighborhood_definition_id" {
    columns     = [column.neighborhood_definition_id]
    ref_columns = [table.neighborhood_definitions.column.neighborhood_definition_id]
    on_delete   = RESTRICT
  }

  index "idx_neighborhoods_neighborhood_definition_id" {
    columns = [column.neighborhood_definition_id]
  }

  # Names are unique within a definition.
  index "idx_neighborhoods_definition_name_unique" {
    unique = true
    on {
      column = column.neighborhood_definition_id
    }
    on {
      expr = "core.normalize_name(name)"
    }
  }

  # The target of parcel_neighborhoods' composite foreign key.
  index "idx_neighborhoods_id_definition_id" {
    unique  = true
    columns = [column.neighborhood_id, column.neighborhood_definition_id]
  }
}

table "neighborhoods_history" {
  schema = schema.core

  column "neighborhood_history_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "neighborhood_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type = uuid
    null = false
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  # Null in rows copied before neighborhoods had a definition.
  column "neighborhood_definition_id" {
    type = bigint
    null = true
  }

  column "system_valid_range" {
    type = tstzrange
    null = false
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.neighborhood_history_id]
  }

  index "idx_neighborhoods_history_neighborhood_id" {
    columns = [column.neighborhood_id]
  }
}

##############################
### Lookup Tables
##############################

table "affordance_types" {
  schema = schema.core

  column "affordance_type_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "code" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  // Whether an affordance of this type must name a zoning, as a base
  // zoning type's must. Enforced by check_affordance_requires_zoning and
  // check_affordance_type_requires_zoning
  // (docs/archive/affordance-type-writes/spec.md, Enforcing requires_zoning)
  column "requires_zoning" {
    type    = boolean
    null    = false
    default = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.affordance_type_id]
  }

  index "idx_affordance_types_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_affordance_types_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  // Names are unique by core.normalize_name, as land use names are
  // (docs/archive/land-use-writes/spec.md, Normalized names)
  index "idx_affordance_types_name_unique" {
    unique = true
    on {
      expr = "core.normalize_name(name)"
    }
  }
}

table "countries" {
  schema  = schema.core
  comment = "PR, GU, VI, AS and MP are also US administrative areas; addresses use either form (docs/countries-and-administrative-areas/spec.md)"

  // PR, GU, VI, AS and MP are both countries and US administrative areas.
  // Addresses are stored as written: country PR, or country US with area PR.
  // Code that selects, groups or validates addresses in a territory must
  // handle both (docs/archive/countries-and-administrative-areas/spec.md, "US
  // territories have two forms").

  column "country_id" {
    type = bigint
    null = false

    // IDs below 1000 are left for loaders that assign their own.
    identity {
      generated = ALWAYS
      start     = 1000
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "code" {
    type = varchar(2)
    null = false
  }

  column "name" {
    type = varchar(100)
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.country_id]
  }

  index "idx_countries_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_countries_code" {
    unique  = true
    columns = [column.code]
  }

}

table "administrative_areas" {
  schema  = schema.core
  comment = "PR, GU, VI, AS and MP are also countries; addresses use either form (docs/countries-and-administrative-areas/spec.md)"

  // PR, GU, VI, AS and MP are both countries and US administrative areas.
  // Addresses are stored as written: country PR, or country US with area PR.
  // Code that selects, groups or validates addresses in a territory must
  // handle both (docs/archive/countries-and-administrative-areas/spec.md, "US
  // territories have two forms").

  column "administrative_area_id" {
    type = bigint
    null = false

    // IDs below 10000 are left for loaders that assign their own.
    identity {
      generated = ALWAYS
      start     = 10000
    }
  }

  column "country_id" {
    type = bigint
    null = false
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "code" {
    type = varchar(10)
    null = false
  }

  column "name" {
    type = varchar(100)
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.administrative_area_id]
  }

  index "idx_administrative_areas_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  // The key address_attributes' fk_country_id_administrative_area_id
  // references: an address's area must belong to its country. Leads with
  // country_id, so it also serves lookups by country.
  index "idx_administrative_areas_country_id_administrative_area_id" {
    unique  = true
    columns = [column.country_id, column.administrative_area_id]
  }

  // A code is unique within its country.
  index "idx_administrative_areas_country_id_code" {
    unique         = true
    columns        = [column.country_id, column.code]
    nulls_distinct = false
  }

  foreign_key "fk_country_id" {
    columns     = [column.country_id]
    ref_columns = [table.countries.column.country_id]
    on_delete   = RESTRICT
  }

}

table "country_names" {
  schema  = schema.core
  comment = "Names addresses use for a country, including its own; filled by loaders (docs/countries-and-administrative-areas/spec.md)"

  column "country_name_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  // Unique through idx_country_names_normalized below.
  column "name" {
    type = varchar(200)
    null = false
  }

  column "country_id" {
    type = bigint
    null = false
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.country_name_id]
  }

  index "idx_country_names_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_country_names_country_id" {
    columns = [column.country_id]
  }

  // A normalized name finds at most one country. core.search_normalize is
  // created in an earlier migration, so no depends_on is needed.
  index "idx_country_names_normalized" {
    unique = true
    on {
      expr = "core.search_normalize(name)"
    }
  }

  foreign_key "fk_country_id" {
    columns     = [column.country_id]
    ref_columns = [table.countries.column.country_id]
    on_delete   = CASCADE
  }

}

table "land_uses" {
  schema = schema.core

  column "land_use_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "land_use_type_id" {
    type = bigint
    null = true
  }

  column "code" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.land_use_id]
  }

  foreign_key "fk_land_use_type_id" {
    columns     = [column.land_use_type_id]
    ref_columns = [table.land_use_types.column.land_use_type_id]
    on_delete   = RESTRICT
  }

  index "idx_land_uses_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_land_uses_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  // Names are unique by core.normalize_name: case, surrounding whitespace
  // and composed or decomposed accents don't make a new name
  // (docs/archive/land-use-writes/spec.md, Normalized names)
  index "idx_land_uses_name_unique" {
    unique = true
    on {
      expr = "core.normalize_name(name)"
    }
  }
}

table "land_use_types" {
  schema = schema.core

  column "land_use_type_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "code" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.land_use_type_id]
  }

  index "idx_land_use_types_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_land_use_types_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  // Names are unique by core.normalize_name: case, surrounding whitespace
  // and composed or decomposed accents don't make a new name
  // (docs/archive/land-use-writes/spec.md, Normalized names)
  index "idx_land_use_types_name_unique" {
    unique = true
    on {
      expr = "core.normalize_name(name)"
    }
  }
}

table "improvement_types" {
  schema = schema.core

  column "improvement_type_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legacy_id" {
    type = text
    null = true
  }

  column "code" {
    type = text
    null = true
  }

  column "name" {
    type = text
    null = false
  }

  column "description" {
    type = text
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.improvement_type_id]
  }

  index "idx_improvement_types_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_improvement_types_legacy_id" {
    unique  = true
    columns = [column.legacy_id]
  }

  // Names are unique by core.normalize_name, as land use names are
  // (docs/archive/improvement-type-writes/spec.md, Schema change)
  index "idx_improvement_types_name_unique" {
    unique = true
    on {
      expr = "core.normalize_name(name)"
    }
  }
}

##############################
### Search Functions
##############################

// Normalises text for address search: runs of anything but letters and digits
// become one space, then trim and lowercase. The reader calls it on the query
// and the trigram index calls it on formatted_address, so both see the same
// string (docs/archive/parcel-search/spec.md). Names are schema-qualified instead of
// setting search_path, so the function can't be redirected.
function "search_normalize" {
  schema = schema.core
  lang   = "sql"
  arg "input" {
    type = text
  }
  return     = text
  volatility = IMMUTABLE
  strict     = true
  parallel   = SAFE
  as         = "SELECT pg_catalog.lower(pg_catalog.btrim(pg_catalog.regexp_replace(input, '[^[:alnum:]]+', ' ', 'g')))"
}

##############################
### Name Functions
##############################

// Trims Unicode whitespace (spaces, tabs, line breaks, no-break and
// ideographic spaces) from both ends of a name. pg_unicode_fast makes
// [[:space:]] the Unicode White_Space property, whatever the database's
// locale. The writer trims names with it before storing them
// (docs/archive/land-use-writes/spec.md, Normalized names).
function "trim_space" {
  schema = schema.core
  lang   = "sql"
  arg "input" {
    type = text
  }
  return     = text
  volatility = IMMUTABLE
  strict     = true
  parallel   = SAFE
  as         = "SELECT pg_catalog.regexp_replace(input COLLATE pg_catalog.pg_unicode_fast, '^[[:space:]]+|[[:space:]]+$', '', 'g')"
}

// Decides when two names are the same name: trimmed, then Unicode canonical
// caseless matching (NFD, case fold, then NFC). It folds case, including
// ß and final sigma, and matches composed and decomposed accents, but keeps
// accents, punctuation and inner spaces. The built-in pg_unicode_fast
// collation makes it the same in every database, so it's honestly
// IMMUTABLE; after a Postgres major upgrade, reindex the indexes that use it
// (docs/archive/land-use-writes/spec.md, Normalized names). Its body calls
// core.trim_space, which must exist first.
function "normalize_name" {
  schema = schema.core
  lang   = "sql"
  arg "input" {
    type = text
  }
  return     = text
  volatility = IMMUTABLE
  strict     = true
  parallel   = SAFE
  as         = "SELECT pg_catalog.normalize(pg_catalog.casefold(pg_catalog.normalize(core.trim_space(input), 'NFD') COLLATE pg_catalog.pg_unicode_fast), 'NFC')"
  depends_on = [function.trim_space]
}

##############################
### Jobs
##############################

// The batch job queue, and the operations clients follow: one row is both
// (docs/archive/batch-jobs/spec.md, The operations table). Working state, so no
// history twin; operation retention deletes finished rows.
table "operations" {
  schema = schema.jobs

  column "operation_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  // The kind's module, and its full name, <module>.<name>.
  column "module" {
    type = text
    null = false
  }

  column "kind" {
    type = text
    null = false
  }

  column "state" {
    type = text
    null = false
  }

  // The mesh request, binary protobuf.
  column "request" {
    type = bytea
    null = true
  }

  // A google.protobuf.Any holding the mesh response, binary protobuf, when
  // the kind has one.
  column "response" {
    type = bytea
    null = true
  }

  // A google.rpc.Status, binary protobuf.
  column "error" {
    type = bytea
    null = true
  }

  column "progress_done" {
    type = bigint
    null = true
  }

  column "progress_total" {
    type = bigint
    null = true
  }

  // Raised on each claim.
  column "attempt" {
    type    = integer
    null    = false
    default = 0
  }

  // Copied from the kind when queued.
  column "max_attempts" {
    type = integer
    null = false
  }

  // Not claimed before this; retry backoff sets it.
  column "run_after" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  // The claiming worker, <host>/<pid>/<n>.
  column "lease_owner" {
    type = text
    null = true
  }

  column "lease_expires_at" {
    type = timestamptz
    null = true
  }

  column "cancel_requested_at" {
    type = timestamptz
    null = true
  }

  column "concurrency_key" {
    type = text
    null = true
  }

  column "periodic" {
    type    = boolean
    null    = false
    default = false
  }

  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  // The first claim.
  column "started_at" {
    type = timestamptz
    null = true
  }

  column "ended_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.operation_id]
  }

  index "idx_operations_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  // Claiming: a module's queued jobs, earliest first.
  index "idx_operations_claim" {
    columns = [column.module, column.run_after]
    where   = "(state = 'queued')"
  }

  // The reaper: expired leases.
  index "idx_operations_lease" {
    columns = [column.lease_expires_at]
    where   = "(state = 'running')"
  }

  // Two jobs with the same concurrency key never run at once.
  index "idx_operations_running_key" {
    unique  = true
    columns = [column.concurrency_key]
    where   = "(state = 'running')"
  }

  // At most one queued or running job of each periodic kind.
  index "idx_operations_live_periodic" {
    unique  = true
    columns = [column.kind]
    where   = "(periodic AND state IN ('queued', 'running'))"
  }

  // Retention: finished operations, oldest first.
  index "idx_operations_ended" {
    columns = [column.ended_at]
    where   = "(ended_at IS NOT NULL)"
  }

  // ListOperations: newest first, all kinds or one.
  index "idx_operations_list" {
    on {
      column = column.created_at
      desc   = true
    }
    on {
      column = column.operation_id
      desc   = true
    }
  }

  index "idx_operations_kind_list" {
    on {
      column = column.kind
    }
    on {
      column = column.created_at
      desc   = true
    }
    on {
      column = column.operation_id
      desc   = true
    }
  }

  check "chk_operations_state" {
    expr = "state IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')"
  }

  // ended_at is set exactly when the state is final.
  check "chk_operations_ended" {
    expr = "(state IN ('succeeded', 'failed', 'cancelled')) = (ended_at IS NOT NULL)"
  }

  // A lease exists exactly while running.
  check "chk_operations_lease" {
    expr = "(state = 'running') = (lease_owner IS NOT NULL) AND (state = 'running') = (lease_expires_at IS NOT NULL)"
  }

  check "chk_operations_response" {
    expr = "response IS NULL OR state = 'succeeded'"
  }

  check "chk_operations_error" {
    expr = "error IS NULL OR state IN ('failed', 'cancelled')"
  }
}

##############################
### Real Property Assessment
##############################

// Snapshots of the jurisdiction's data, written as files by a batch job
// (docs/archive/modeling-datasets/spec.md, Tables). Immutable once written, so no
// history twin. A dataset and all its files are inserted in one transaction.
table "modeling_datasets" {
  schema = schema.real_property_assessment

  column "modeling_dataset_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "legal_as_of" {
    type = timestamptz
    null = false
  }

  column "sales_since" {
    type = timestamptz
    null = false
  }

  // The code filter as requested, public_ids. Null when there was none.
  column "transfer_code_ids" {
    type = sql("uuid[]")
    null = true
  }

  // The valuation's public_id. No foreign key: the dataset holds the values,
  // and the valuation's later fate doesn't change them.
  column "valuation_id" {
    type = uuid
    null = true
  }

  // The snapshot's system time.
  column "read_at" {
    type = timestamptz
    null = false
  }

  // The version of the file layout, <major>.<minor>.
  column "schema_version" {
    type = text
    null = false
  }

  // The public_id of the operation that made the dataset. No foreign key:
  // operations are deleted after their retention.
  column "operation_id" {
    type = uuid
    null = false
  }

  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.modeling_dataset_id]
  }

  index "idx_modeling_datasets_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  // One dataset per operation, so a retry never records a second one.
  index "idx_modeling_datasets_operation_id" {
    unique  = true
    columns = [column.operation_id]
  }

  // ListModelingDatasets: newest first.
  index "idx_modeling_datasets_list" {
    on {
      column = column.created_at
      desc   = true
    }
    on {
      column = column.modeling_dataset_id
      desc   = true
    }
  }

  check "chk_modeling_datasets_sales_since" {
    expr = "sales_since <= legal_as_of"
  }

  // Null is the only way to say "no filter". cardinality is null for a null
  // array, so the check passes.
  check "chk_modeling_datasets_transfer_code_ids" {
    expr = "cardinality(transfer_code_ids) > 0 AND array_position(transfer_code_ids, NULL) IS NULL"
  }

  check "chk_modeling_datasets_schema_version" {
    expr = "schema_version ~ '^[0-9]+\\.[0-9]+$'"
  }
}

// The catalog of dataset files (docs/archive/object-storage/spec.md, Catalog
// rows). Rows are inserted already recorded, since nothing is uploaded.
table "modeling_dataset_files" {
  schema = schema.real_property_assessment

  column "modeling_dataset_file_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  // The last part of the object's key.
  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "modeling_dataset_id" {
    type = bigint
    null = false
  }

  // parcels, manifest and so on, as in the manifest.
  column "name" {
    type = text
    null = false
  }

  // Null for the manifest.
  column "row_count" {
    type = bigint
    null = true
  }

  column "object_key" {
    type = text
    null = true
  }

  column "status" {
    type = text
    null = false
  }

  column "size_bytes" {
    type = bigint
    null = false
  }

  // No check lists the algorithms, so adding one needs no migration.
  column "checksum_algorithm" {
    type = text
    null = false
  }

  column "checksum" {
    type = bytea
    null = false
  }

  column "content_type" {
    type = text
    null = false
  }

  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "recorded_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.modeling_dataset_file_id]
  }

  foreign_key "fk_modeling_dataset_id" {
    columns     = [column.modeling_dataset_id]
    ref_columns = [table.modeling_datasets.column.modeling_dataset_id]
    on_delete   = RESTRICT
  }

  index "idx_modeling_dataset_files_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_modeling_dataset_files_object_key" {
    unique  = true
    columns = [column.object_key]
  }

  // Also finds a dataset's files, for reads and the foreign key.
  index "idx_modeling_dataset_files_dataset_name" {
    unique  = true
    columns = [column.modeling_dataset_id, column.name]
  }

  check "chk_modeling_dataset_files_size" {
    expr = "size_bytes > 0"
  }

  check "chk_modeling_dataset_files_status_values" {
    expr = "status IN ('pending', 'recorded')"
  }

  // A recorded row has its key and time; a pending one has neither.
  check "chk_modeling_dataset_files_status" {
    expr = "(status = 'recorded') = (object_key IS NOT NULL) AND (status = 'recorded') = (recorded_at IS NOT NULL)"
  }
}

// Modeling runs: the values a tool's models gave a dataset's parcels, with the
// evidence behind them (docs/archive/modeling-runs/spec.md, Tables). A run, its groups
// and its files are recorded in one transaction and never change, so no history
// twin.
table "modeling_runs" {
  schema = schema.real_property_assessment

  column "modeling_run_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "modeling_dataset_id" {
    type = bigint
    null = false
  }

  // The run this one is a new version of.
  column "revises_id" {
    type = bigint
    null = true
  }

  // What the values are for: whole properties, or land alone.
  column "value_kind" {
    type = text
    null = false
  }

  // The property run that goes with a land run.
  column "property_run_id" {
    type = bigint
    null = true
  }

  column "land_method" {
    type = text
    null = true
  }

  column "land_method_description" {
    type = text
    null = true
  }

  // A calendar date, with no time zone.
  column "valuation_date" {
    type = date
    null = false
  }

  // The version of the run's files, <major>.<minor>.
  column "format_version" {
    type = text
    null = false
  }

  column "tool_name" {
    type = text
    null = false
  }

  column "tool_version" {
    type = text
    null = false
  }

  column "notes" {
    type = text
    null = true
  }

  // The public_id of the operation that recorded the run. No foreign key:
  // operations are deleted after their retention.
  column "operation_id" {
    type = uuid
    null = false
  }

  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.modeling_run_id]
  }

  foreign_key "fk_modeling_dataset_id" {
    columns     = [column.modeling_dataset_id]
    ref_columns = [table.modeling_datasets.column.modeling_dataset_id]
    on_delete   = RESTRICT
  }

  foreign_key "fk_revises_id" {
    columns     = [column.revises_id]
    ref_columns = [table.modeling_runs.column.modeling_run_id]
    on_delete   = RESTRICT
  }

  foreign_key "fk_property_run_id" {
    columns     = [column.property_run_id]
    ref_columns = [table.modeling_runs.column.modeling_run_id]
    on_delete   = RESTRICT
  }

  index "idx_modeling_runs_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  // One run per operation, so a retry never records a second one.
  index "idx_modeling_runs_operation_id" {
    unique  = true
    columns = [column.operation_id]
  }

  // ListModelingRuns: newest first.
  index "idx_modeling_runs_list" {
    on {
      column = column.created_at
      desc   = true
    }
    on {
      column = column.modeling_run_id
      desc   = true
    }
  }

  // ListModelingRuns for one dataset. Also serves the foreign key.
  index "idx_modeling_runs_dataset_list" {
    on {
      column = column.modeling_dataset_id
    }
    on {
      column = column.created_at
      desc   = true
    }
    on {
      column = column.modeling_run_id
      desc   = true
    }
  }

  check "chk_modeling_runs_value_kind" {
    expr = "value_kind IN ('property', 'land')"
  }

  // Null passes: chk_modeling_runs_land_method says when it may be.
  check "chk_modeling_runs_land_method_values" {
    expr = "land_method IN ('vacant_sales', 'buildings_zeroed', 'residual', 'allocation', 'other')"
  }

  check "chk_modeling_runs_land_method" {
    expr = "(value_kind = 'land') = (land_method IS NOT NULL)"
  }

  // Required for two methods, and never set without a method.
  check "chk_modeling_runs_land_method_description" {
    expr = "(land_method IS NOT NULL OR land_method_description IS NULL) AND (land_method NOT IN ('allocation', 'other') OR land_method_description IS NOT NULL)"
  }

  check "chk_modeling_runs_property_run" {
    expr = "property_run_id IS NULL OR value_kind = 'land'"
  }

  check "chk_modeling_runs_format_version" {
    expr = "format_version ~ '^[0-9]+\\.[0-9]+$'"
  }
}

// A run's model groups, in its manifest's order.
table "modeling_run_model_groups" {
  schema = schema.real_property_assessment

  column "modeling_run_model_group_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "modeling_run_id" {
    type = bigint
    null = false
  }

  // From 0, in the manifest's order.
  column "position" {
    type = integer
    null = false
  }

  // The group's ID in the run's files. It has no meaning outside the run.
  column "group_key" {
    type = text
    null = false
  }

  column "name" {
    type = text
    null = false
  }

  column "models" {
    type = sql("text[]")
    null = false
  }

  column "ensemble" {
    type = text
    null = true
  }

  column "ensemble_description" {
    type = text
    null = true
  }

  column "parcel_count" {
    type = bigint
    null = false
  }

  // How many of the parcels' values are below zero.
  column "negative_value_count" {
    type = bigint
    null = false
  }

  column "sale_count" {
    type = bigint
    null = false
  }

  // How well the contributions add up (docs/archive/modeling-runs/spec.md, Adding up).
  // Each pair is null when the run doesn't have that contributions file.
  column "parcel_largest_gap_ratio" {
    type = double_precision
    null = true
  }

  column "parcel_rows_off_count" {
    type = bigint
    null = true
  }

  column "sale_largest_gap_ratio" {
    type = double_precision
    null = true
  }

  column "sale_rows_off_count" {
    type = bigint
    null = true
  }

  primary_key {
    columns = [column.modeling_run_model_group_id]
  }

  foreign_key "fk_modeling_run_id" {
    columns     = [column.modeling_run_id]
    ref_columns = [table.modeling_runs.column.modeling_run_id]
    on_delete   = RESTRICT
  }

  index "idx_modeling_run_model_groups_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  // Also finds a run's groups in order, for reads and the foreign key.
  index "idx_modeling_run_model_groups_run_position" {
    unique  = true
    columns = [column.modeling_run_id, column.position]
  }

  index "idx_modeling_run_model_groups_run_key" {
    unique  = true
    columns = [column.modeling_run_id, column.group_key]
  }

  check "chk_modeling_run_model_groups_models" {
    expr = "cardinality(models) > 0 AND array_position(models, NULL) IS NULL"
  }

  // Null passes: chk_modeling_run_model_groups_ensemble says when it may be.
  check "chk_modeling_run_model_groups_ensemble_values" {
    expr = "ensemble IN ('median', 'mean', 'local', 'other')"
  }

  check "chk_modeling_run_model_groups_ensemble" {
    expr = "(cardinality(models) > 1) = (ensemble IS NOT NULL)"
  }

  check "chk_modeling_run_model_groups_ensemble_description" {
    expr = "(ensemble IS NOT NULL OR ensemble_description IS NULL) AND (ensemble <> 'other' OR ensemble_description IS NOT NULL)"
  }

  check "chk_modeling_run_model_groups_counts" {
    expr = "position >= 0 AND parcel_count > 0 AND sale_count >= 0 AND negative_value_count BETWEEN 0 AND parcel_count"
  }

  check "chk_modeling_run_model_groups_parcel_gaps" {
    expr = "(parcel_largest_gap_ratio IS NULL) = (parcel_rows_off_count IS NULL) AND parcel_largest_gap_ratio >= 0 AND parcel_rows_off_count BETWEEN 0 AND parcel_count"
  }

  check "chk_modeling_run_model_groups_sale_gaps" {
    expr = "(sale_largest_gap_ratio IS NULL) = (sale_rows_off_count IS NULL) AND sale_largest_gap_ratio >= 0 AND sale_rows_off_count BETWEEN 0 AND sale_count"
  }
}

// The catalog of run files (docs/archive/object-storage/spec.md, Catalog rows).
// A row is inserted as pending when its upload URL is issued, before there's a
// run. The storage package inserts it, and the name is set after.
table "modeling_run_files" {
  schema = schema.real_property_assessment

  column "modeling_run_file_id" {
    type = bigint
    null = false

    identity {
      generated = ALWAYS
    }
  }

  // The upload ID, and the last part of the object's key.
  column "public_id" {
    type    = uuid
    null    = false
    default = sql("gen_random_uuid()")
  }

  column "modeling_run_id" {
    type = bigint
    null = true
  }

  // manifest, predictions and so on, as in the spec, without the extension.
  column "name" {
    type = text
    null = true
  }

  // Null for the manifest and settings.
  column "row_count" {
    type = bigint
    null = true
  }

  column "object_key" {
    type = text
    null = true
  }

  column "status" {
    type = text
    null = false
  }

  column "size_bytes" {
    type = bigint
    null = false
  }

  // No check lists the algorithms, so adding one needs no migration.
  column "checksum_algorithm" {
    type = text
    null = false
  }

  column "checksum" {
    type = bytea
    null = false
  }

  column "content_type" {
    type = text
    null = false
  }

  column "created_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "recorded_at" {
    type = timestamptz
    null = true
  }

  column "system_updated_at" {
    type    = timestamptz
    null    = false
    default = sql("now()")
  }

  column "trace_id" {
    type = varchar(32)
    null = false
  }

  primary_key {
    columns = [column.modeling_run_file_id]
  }

  foreign_key "fk_modeling_run_id" {
    columns     = [column.modeling_run_id]
    ref_columns = [table.modeling_runs.column.modeling_run_id]
    on_delete   = RESTRICT
  }

  index "idx_modeling_run_files_public_id" {
    unique  = true
    columns = [column.public_id]
  }

  index "idx_modeling_run_files_object_key" {
    unique  = true
    columns = [column.object_key]
  }

  // Also finds a run's files, for reads and the foreign key.
  index "idx_modeling_run_files_run_name" {
    unique  = true
    columns = [column.modeling_run_id, column.name]
  }

  check "chk_modeling_run_files_size" {
    expr = "size_bytes > 0"
  }

  check "chk_modeling_run_files_status_values" {
    expr = "status IN ('pending', 'recorded')"
  }

  // A recorded row has its key and time; a pending one has neither.
  check "chk_modeling_run_files_status" {
    expr = "(status = 'recorded') = (object_key IS NOT NULL) AND (status = 'recorded') = (recorded_at IS NOT NULL)"
  }

  // Not the other way round: the run is set just before the row is marked
  // recorded, in the same transaction.
  check "chk_modeling_run_files_recorded" {
    expr = "status <> 'recorded' OR (modeling_run_id IS NOT NULL AND name IS NOT NULL)"
  }
}

##############################
### Geometry Functions
##############################

function "get_parcel_tiles" {
  schema = schema.core
  lang   = "plpgsql"
  // Function Arguments
  arg "z" {
    type = integer
  }

  arg "x" {
    type = integer
  }

  arg "y" {
    type = integer
  }
  // Return Type
  return = bytea
  // Modifiers (Performance & Security)
  volatility = STABLE
  strict     = true
  parallel   = SAFE
  // The Execution Body
  as = <<-SQL
    DECLARE
      mvt bytea;
      bounds extensions.geometry;
    BEGIN
       -- Guard against invalid zoom levels causing ST_TileEnvelope to overflow
      IF z < 0 OR z > 24 THEN
          RETURN NULL;
      END IF;
      
      bounds := extensions.ST_TileEnvelope(z, x, y);
      
      WITH tile AS (
        SELECT 
            pg.feature_id AS id,
            -- Clip the geometry to the tile boundary for performance
            extensions.ST_AsMVTGeom(extensions.ST_Transform(pg.geom_web, 3857), bounds, 4096, 256, true) AS geom
        FROM 
            core.parcels p
        JOIN
            geo.parcel_geometry pg ON p.parcel_id = pg.parcel_id
        WHERE 
            p.is_voided = false AND
            pg.legal_valid_range @> NOW() AND
            extensions.ST_Intersects(pg.geom_web, extensions.ST_Transform(bounds, 4326))
      )
      SELECT extensions.ST_AsMVT(tile, 'parcels', 4096, 'geom', 'id')
      INTO mvt
      FROM tile;
      RETURN mvt;
    END;
  SQL
}

function "generate_secure_mvt_id" {
  schema = schema.geo
  lang   = "plpgsql"

  return = bigint

  // Modifiers (Performance & Security)
  volatility = VOLATILE
  parallel   = SAFE

  as = <<-SQL
    DECLARE
        b bytea := extensions.gen_random_bytes(7);
        res bigint := 0;
    BEGIN
        res := (get_byte(b, 0)::bigint << 48) |
               (get_byte(b, 1)::bigint << 40) |
               (get_byte(b, 2)::bigint << 32) |
               (get_byte(b, 3)::bigint << 24) |
               (get_byte(b, 4)::bigint << 16) |
               (get_byte(b, 5)::bigint << 8) |
               (get_byte(b, 6)::bigint);
               
        RETURN GREATEST(1, res & 9007199254740991);
    END;
  SQL
}

function "get_primary_improvements" {
  schema = schema.core
  lang   = "plpgsql"

  arg "parcel_ids" {
    type = sql("bigint[]")
  }

  arg "target_time" {
    type = timestamptz
  }

  return = sql("TABLE(parcel_id bigint, improvement_id bigint)")

  volatility = STABLE
  parallel   = SAFE

  as = <<-SQL
    BEGIN
      RETURN QUERY
      SELECT 
        sub.parcel_id, 
        sub.improvement_id
      FROM (
        SELECT 
          pi.parcel_id,
          pi.improvement_id,
          ROW_NUMBER() OVER (
            PARTITION BY pi.parcel_id 
            ORDER BY 
              pi.is_primary DESC, 
              COALESCE(ia.area_sq_m, 0.0) DESC, 
              pi.improvement_id ASC
          ) as rn
        FROM 
          core.parcel_improvements pi
        LEFT JOIN 
          core.improvement_attributes ia ON pi.improvement_id = ia.improvement_id 
          AND ia.legal_valid_range @> target_time
        WHERE 
          pi.parcel_id = ANY(parcel_ids)
          AND pi.legal_valid_range @> target_time
      ) AS sub
      WHERE 
        sub.rn = 1;
    END;
  SQL
}

##############################
### History Triggers
##############################
trigger "record_system_settings_history" {
  # Attach it to the base table
  on = table.system_settings

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_system_settings_history
  }
}

trigger "record_parcels_history" {
  # Attach it to the current-state table
  on = table.parcels

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcels_history
  }
}

trigger "record_parcel_geometry_history" {
  # Attach it to the current-state table
  on = table.parcel_geometry

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcel_geometry_history
  }
}

trigger "record_parcel_attributes_history" {
  # Attach it to the current-state table
  on = table.parcel_attributes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcel_attributes_history
  }
}

trigger "record_parcel_parties_history" {
  # Attach it to the current-state table
  on = table.parcel_parties

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcel_parties_history
  }
}

trigger "record_parcel_affordances_history" {
  # Attach it to the current-state table
  on = table.parcel_affordances

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcel_affordances_history
  }
}

trigger "record_parcel_neighborhoods_history" {
  # Attach it to the current-state table
  on = table.parcel_neighborhoods

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcel_neighborhoods_history
  }
}

trigger "record_improvements_history" {
  # Attach it to the current-state table
  on = table.improvements

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvements_history
  }
}

trigger "record_improvement_geometry_history" {
  # Attach it to the current-state table
  on = table.improvement_geometry

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_geometry_history
  }
}

trigger "record_improvement_attributes_history" {
  # Attach it to the current-state table
  on = table.improvement_attributes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_attributes_history
  }
}

trigger "record_improvement_parties_history" {
  # Attach it to the current-state table
  on = table.improvement_parties

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_parties_history
  }
}

trigger "record_improvement_conditions_history" {
  # Attach it to the current-state table
  on = table.improvement_conditions

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_conditions_history
  }
}

trigger "record_improvement_condition_attributes_history" {
  # Attach it to the current-state table
  on = table.improvement_condition_attributes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_condition_attributes_history
  }
}

trigger "record_improvement_qualities_history" {
  # Attach it to the current-state table
  on = table.improvement_qualities

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_qualities_history
  }
}

trigger "record_improvement_quality_attributes_history" {
  # Attach it to the current-state table
  on = table.improvement_quality_attributes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_quality_attributes_history
  }
}

trigger "record_parcel_improvements_history" {
  # Attach it to the current-state table
  on = table.parcel_improvements

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcel_improvements_history
  }
}

trigger "record_zoning_history" {
  # Attach it to the current-state table
  on = table.zoning

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_zoning_history
  }
}

trigger "record_zoning_attributes_history" {
  # Attach it to the current-state table
  on = table.zoning_attributes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_zoning_attributes_history
  }
}

trigger "record_parties_history" {
  # Attach it to the current-state table
  on = table.parties

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parties_history
  }
}

trigger "record_party_attributes_history" {
  # Attach it to the current-state table
  on = table.party_attributes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_party_attributes_history
  }
}

trigger "record_addresses_history" {
  # Attach it to the current-state table
  on = table.addresses

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_addresses_history
  }
}

trigger "record_address_attributes_history" {
  # Attach it to the current-state table
  on = table.address_attributes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_address_attributes_history
  }
}

trigger "record_real_property_transfers_history" {
  # Attach it to the current-state table
  on = table.real_property_transfers

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_real_property_transfers_history
  }
}

trigger "record_real_property_transfer_party_parcels_history" {
  # Attach it to the current-state table
  on = table.real_property_transfer_party_parcels

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_real_property_transfer_party_parcels_history
  }
}

trigger "record_real_property_transfer_party_improvements_history" {
  # Attach it to the current-state table
  on = table.real_property_transfer_party_improvements

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_real_property_transfer_party_improvements_history
  }
}

trigger "record_real_property_transfer_code_assignments_history" {
  # Attach it to the current-state table
  on = table.real_property_transfer_code_assignments

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_real_property_transfer_code_assignments_history
  }
}

trigger "record_real_property_transfer_codes_history" {
  # Attach it to the current-state table
  on = table.real_property_transfer_codes

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_real_property_transfer_codes_history
  }
}

trigger "record_real_property_transfer_code_types_history" {
  # Attach it to the current-state table
  on = table.real_property_transfer_code_types

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_real_property_transfer_code_types_history
  }
}

trigger "record_valuations_history" {
  # Attach it to the current-state table
  on = table.valuations

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_valuations_history
  }
}

trigger "record_parcel_valuations_history" {
  # Attach it to the current-state table
  on = table.parcel_valuations

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_parcel_valuations_history
  }
}

trigger "record_improvement_valuations_history" {
  # Attach it to the current-state table
  on = table.improvement_valuations

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_improvement_valuations_history
  }
}

trigger "record_neighborhood_definitions_history" {
  # Attach it to the current-state table
  on = table.neighborhood_definitions

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_neighborhood_definitions_history
  }
}

trigger "record_neighborhoods_history" {
  # Attach it to the current-state table
  on = table.neighborhoods

  # Fire before the transaction is validated, as only that
  # allows commiting the new system_updated_at value
  # to the new base table record. If the base table update
  # then fails because of data type issues, it's fine because
  # the whole transaction will be rolled back
  before {
    insert = false
    update = true
    delete = true
  }

  for = ROW

  # Point to the function that has the archive logic
  execute {
    function = function.record_neighborhoods_history
  }
}

trigger "history_immutable" {
  for_each = [
    table.parcels_history, table.parcel_geometry_history, table.parcel_attributes_history,
    table.parcel_affordances_history, table.parcel_neighborhoods_history, table.improvements_history,
    table.improvement_geometry_history, table.improvement_attributes_history, table.improvement_conditions_history,
    table.improvement_condition_attributes_history, table.parcel_improvements_history,
    table.zoning_history, table.zoning_attributes_history,
    table.parties_history, table.party_attributes_history, table.addresses_history,
    table.address_attributes_history, table.real_property_transfers_history, table.real_property_transfer_party_parcels_history,
    table.real_property_transfer_party_improvements_history, table.real_property_transfer_code_assignments_history, table.real_property_transfer_codes_history,
    table.real_property_transfer_code_types_history, table.valuations_history, table.parcel_valuations_history,
    table.improvement_valuations_history, table.neighborhood_definitions_history, table.neighborhoods_history
  ]
  on = each.value

  before {
    insert   = false
    update   = true
    delete   = true
    truncate = true
  }

  for = STATEMENT

  execute {
    function = function.prevent_history_tampering
  }
}

##############################
### Timestamp Triggers
##############################

// Lookup tables have no history twin, so no history trigger moves their
// system_updated_at on update. This does
// (docs/archive/countries-and-administrative-areas/spec.md and
// docs/archive/lookup-system-updated-at/spec.md).
function "touch_system_updated_at" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger

  as = <<-SQL
      BEGIN
        NEW.system_updated_at = now();
        RETURN NEW;
      END;
  SQL
}

trigger "touch_countries_system_updated_at" {
  on = table.countries

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_administrative_areas_system_updated_at" {
  on = table.administrative_areas

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_country_names_system_updated_at" {
  on = table.country_names

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_affordance_types_system_updated_at" {
  on = table.affordance_types

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

// An affordance of a type that requires a zoning must name one
// (docs/archive/affordance-type-writes/spec.md, Enforcing requires_zoning). It
// replaces chk_require_origin, which tied the rule to affordance type ID 1.
// Not SECURITY DEFINER: it runs as the caller, who needs SELECT on
// core.affordance_types. Every name is qualified anyway.
//
// The shared advisory lock (class 41) pairs with the exclusive one in
// check_affordance_type_requires_zoning and in the writer
// (services/database-writer/affordance_types.go), so a type can't be
// marked while a zoning-less affordance of it is being written. Each check
// reads after its lock, so it sees the other's commit under READ COMMITTED;
// under REPEATABLE READ or SERIALIZABLE it may not.
function "check_affordance_requires_zoning" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger

  as = <<-SQL
      DECLARE
        type_name text;
        required boolean;
      BEGIN
        IF NEW.zoning_id IS NOT NULL THEN
          RETURN NEW;
        END IF;
        IF TG_OP OPERATOR(pg_catalog.=) 'UPDATE'
           AND OLD.zoning_id IS NULL
           AND OLD.affordance_type_id OPERATOR(pg_catalog.=) NEW.affordance_type_id THEN
          RETURN NEW;
        END IF;

        PERFORM pg_catalog.pg_advisory_xact_lock_shared(41, NEW.affordance_type_id::pg_catalog.int4);

        SELECT t.name, t.requires_zoning INTO type_name, required
        FROM core.affordance_types t
        WHERE t.affordance_type_id OPERATOR(pg_catalog.=) NEW.affordance_type_id;

        IF required THEN
          RAISE EXCEPTION 'an affordance of type "%" must name a zoning', type_name
            USING ERRCODE = 'check_violation',
                  CONSTRAINT = 'chk_affordance_requires_zoning',
                  TABLE = 'parcel_affordances',
                  SCHEMA = 'core';
        END IF;
        RETURN NEW;
      END;
  SQL
}

trigger "check_parcel_affordances_requires_zoning" {
  on = table.parcel_affordances

  before {
    insert = true
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.check_affordance_requires_zoning
  }
}

// A type can't be marked as requiring a zoning while an affordance of it
// has none (docs/archive/affordance-type-writes/spec.md, Enforcing
// requires_zoning). Takes the exclusive side of the class 41 advisory lock
// described on check_affordance_requires_zoning. Runs as the caller, who
// needs SELECT on core.parcel_affordances.
function "check_affordance_type_requires_zoning" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger

  as = <<-SQL
      BEGIN
        IF NOT NEW.requires_zoning OR OLD.requires_zoning THEN
          RETURN NEW;
        END IF;

        PERFORM pg_catalog.pg_advisory_xact_lock(41, NEW.affordance_type_id::pg_catalog.int4);

        IF EXISTS (
          SELECT 1 FROM core.parcel_affordances pa
          WHERE pa.affordance_type_id OPERATOR(pg_catalog.=) NEW.affordance_type_id
            AND pa.zoning_id IS NULL
        ) THEN
          RAISE EXCEPTION 'affordance type "%" has affordances without a zoning', NEW.name
            USING ERRCODE = 'check_violation',
                  CONSTRAINT = 'chk_affordance_type_requires_zoning',
                  TABLE = 'affordance_types',
                  SCHEMA = 'core';
        END IF;
        RETURN NEW;
      END;
  SQL
}

trigger "check_affordance_types_requires_zoning" {
  on = table.affordance_types

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.check_affordance_type_requires_zoning
  }
}

trigger "touch_land_use_types_system_updated_at" {
  on = table.land_use_types

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_land_uses_system_updated_at" {
  on = table.land_uses

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_improvement_types_system_updated_at" {
  on = table.improvement_types

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_operations_system_updated_at" {
  on = table.operations

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_modeling_datasets_system_updated_at" {
  on = table.modeling_datasets

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_modeling_dataset_files_system_updated_at" {
  on = table.modeling_dataset_files

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_modeling_runs_system_updated_at" {
  on = table.modeling_runs

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

trigger "touch_modeling_run_files_system_updated_at" {
  on = table.modeling_run_files

  before {
    insert = false
    update = true
    delete = false
  }

  for = ROW

  execute {
    function = function.touch_system_updated_at
  }
}

##############################
### History Functions
##############################
function "record_system_settings_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.system_settings_history (
            system_setting_id,
            base_currency,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.system_setting_id,
            OLD.base_currency,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the 
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL
}

function "record_parcels_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parcels_history (
            parcel_id,
            public_id,
            legacy_id,
            is_voided,
            voided_at,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.is_voided,
            OLD.voided_at,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL
}

function "record_parcel_geometry_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO geo.parcel_geometry_history (
            parcel_geometry_id,
            parcel_id,
            feature_id,
            geom_web,
            geom_legal,
            local_srid,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_geometry_id,
            OLD.parcel_id,
            OLD.feature_id,
            OLD.geom_web,
            OLD.geom_legal,
            OLD.local_srid,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_parcel_attributes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parcel_attributes_history (
            parcel_attribute_id,
            parcel_id,
            address_id,
            land_use_id,
            land_area_sq_m,
            frontage_m,
            depth_m,
            properties,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_attribute_id,
            OLD.parcel_id,
            OLD.address_id,
            OLD.land_use_id,
            OLD.land_area_sq_m,
            OLD.frontage_m,
            OLD.depth_m,
            OLD.properties,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_parcel_parties_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parcel_parties_history (
            parcel_party_id,
            parcel_id,
            party_id,
            ownership_share,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_party_id,
            OLD.parcel_id,
            OLD.party_id,
            OLD.ownership_share,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_parcel_affordances_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parcel_affordances_history (
            parcel_affordance_id,
            public_id,
            parcel_id,
            zoning_id,
            affordance_type_id,
            source,
            precedence_rank,
            max_far,
            min_lot_size_sq_m,
            max_height_m,
            max_dwelling_units_per_hectare,
            max_lot_coverage_pct,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_affordance_id,
            OLD.public_id,
            OLD.parcel_id,
            OLD.zoning_id,
            OLD.affordance_type_id,
            OLD.source,
            OLD.precedence_rank,
            OLD.max_far,
            OLD.min_lot_size_sq_m,
            OLD.max_height_m,
            OLD.max_dwelling_units_per_hectare,
            OLD.max_lot_coverage_pct,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_parcel_neighborhoods_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parcel_neighborhoods_history (
            parcel_neighborhood_id,
            parcel_id,
            neighborhood_id,
            neighborhood_definition_id,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_neighborhood_id,
            OLD.parcel_id,
            OLD.neighborhood_id,
            OLD.neighborhood_definition_id,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvements_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvements_history (
            improvement_id,
            public_id,
            legacy_id,
            is_voided,
            voided_at,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.is_voided,
            OLD.voided_at,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_geometry_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO geo.improvement_geometry_history (
            improvement_geometry_id,
            improvement_id,
            geom_web,
            geom_legal,
            local_horizontal_srid,
            local_vertical_datum,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_geometry_id,
            OLD.improvement_id,
            OLD.geom_web,
            OLD.geom_legal,
            OLD.local_horizontal_srid,
            OLD.local_vertical_datum,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_attributes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvement_attributes_history (
            improvement_attribute_id,
            improvement_id,
            address_id,
            improvement_type_id,
            improvement_condition_id,
            improvement_quality_id,
            area_sq_m,
            full_bathrooms,
            half_bathrooms,
            bedrooms,
            year_built,
            effective_year_built,
            depreciation_modifier_override,
            quality_adjustment_modifier_override,
            units,
            properties,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_attribute_id,
            OLD.improvement_id,
            OLD.address_id,
            OLD.improvement_type_id,
            OLD.improvement_condition_id,
            OLD.improvement_quality_id,
            OLD.area_sq_m,
            OLD.full_bathrooms,
            OLD.half_bathrooms,
            OLD.bedrooms,
            OLD.year_built,
            OLD.effective_year_built,
            OLD.depreciation_modifier_override,
            OLD.quality_adjustment_modifier_override,
            OLD.units,
            OLD.properties,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_parties_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvement_parties_history (
            improvement_party_id,
            improvement_id,
            party_id,
            ownership_share,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_party_id,
            OLD.improvement_id,
            OLD.party_id,
            OLD.ownership_share,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_conditions_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvement_conditions_history (
            improvement_condition_id,
            public_id,
            legacy_id,
            is_voided,
            voided_at,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_condition_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.is_voided,
            OLD.voided_at,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_condition_attributes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvement_condition_attributes_history (
            improvement_condition_attribute_id,
            improvement_condition_id,
            name,
            depreciation_modifier,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_condition_attribute_id,
            OLD.improvement_condition_id,
            OLD.name,
            OLD.depreciation_modifier,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_qualities_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvement_qualities_history (
            improvement_quality_id,
            public_id,
            legacy_id,
            is_voided,
            voided_at,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_quality_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.is_voided,
            OLD.voided_at,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_quality_attributes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvement_quality_attributes_history (
            improvement_quality_attribute_id,
            improvement_quality_id,
            name,
            quality_adjustment_modifier,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_quality_attribute_id,
            OLD.improvement_quality_id,
            OLD.name,
            OLD.quality_adjustment_modifier,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_parcel_improvements_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parcel_improvements_history (
            parcel_improvement_id,
            parcel_id,
            improvement_id,
            is_primary,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_improvement_id,
            OLD.parcel_id,
            OLD.improvement_id,
            OLD.is_primary,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_zoning_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.zoning_history (
            zoning_id,
            public_id,
            legacy_id,
            is_voided,
            voided_at,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.zoning_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.is_voided,
            OLD.voided_at,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_zoning_attributes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.zoning_attributes_history (
            zoning_attribute_id,
            zoning_id,
            name,
            code,
            max_far,
            min_lot_size_sq_m,
            max_height_m,
            max_dwelling_units_per_hectare,
            max_lot_coverage_pct,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.zoning_attribute_id,
            OLD.zoning_id,
            OLD.name,
            OLD.code,
            OLD.max_far,
            OLD.min_lot_size_sq_m,
            OLD.max_height_m,
            OLD.max_dwelling_units_per_hectare,
            OLD.max_lot_coverage_pct,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_parties_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parties_history (
            party_id,
            public_id,
            legacy_id,
            is_voided,
            voided_at,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.party_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.is_voided,
            OLD.voided_at,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_party_attributes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.party_attributes_history (
            party_attribute_id,
            party_id,
            name,
            address_id,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.party_attribute_id,
            OLD.party_id,
            OLD.name,
            OLD.address_id,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_addresses_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.addresses_history (
            address_id,
            public_id,
            legacy_id,
            is_voided,
            voided_at,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.address_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.is_voided,
            OLD.voided_at,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_address_attributes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.address_attributes_history (
            address_attribute_id,
            address_id,
            country_id,
            administrative_area_id,
            locality,
            sublocality,
            postal_code,
            address_line_1,
            address_line_2,
            address_line_3,
            formatted_address,
            coordinates,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.address_attribute_id,
            OLD.address_id,
            OLD.country_id,
            OLD.administrative_area_id,
            OLD.locality,
            OLD.sublocality,
            OLD.postal_code,
            OLD.address_line_1,
            OLD.address_line_2,
            OLD.address_line_3,
            OLD.formatted_address,
            OLD.coordinates,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_real_property_transfers_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.real_property_transfers_history (
            real_property_transfer_id,
            public_id,
            legacy_id,
            transfer_timestamp,
            transfer_amount,
            deed_book,
            deed_page,
            deed_uri,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.real_property_transfer_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.transfer_timestamp,
            OLD.transfer_amount,
            OLD.deed_book,
            OLD.deed_page,
            OLD.deed_uri,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_real_property_transfer_party_parcels_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.real_property_transfer_party_parcels_history (
            real_property_transfer_party_parcel_id,
            parcel_id,
            real_property_transfer_id,
            party_id,
            is_grantor,
            transferred_share,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.real_property_transfer_party_parcel_id,
            OLD.parcel_id,
            OLD.real_property_transfer_id,
            OLD.party_id,
            OLD.is_grantor,
            OLD.transferred_share,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_real_property_transfer_party_improvements_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.real_property_transfer_party_improvements_history (
            real_property_transfer_party_improvement_id,
            improvement_id,
            real_property_transfer_id,
            party_id,
            is_grantor,
            transferred_share,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.real_property_transfer_party_improvement_id,
            OLD.improvement_id,
            OLD.real_property_transfer_id,
            OLD.party_id,
            OLD.is_grantor,
            OLD.transferred_share,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_real_property_transfer_code_assignments_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.real_property_transfer_code_assignments_history (
            real_property_transfer_code_assignment_id,
            real_property_transfer_id,
            real_property_transfer_code_id,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.real_property_transfer_code_assignment_id,
            OLD.real_property_transfer_id,
            OLD.real_property_transfer_code_id,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_real_property_transfer_codes_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.real_property_transfer_codes_history (
            real_property_transfer_code_id,
            public_id,
            legacy_id,
            real_property_transfer_code_type_id,
            name,
            description,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.real_property_transfer_code_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.real_property_transfer_code_type_id,
            OLD.name,
            OLD.description,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_real_property_transfer_code_types_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.real_property_transfer_code_types_history (
            real_property_transfer_code_type_id,
            public_id,
            legacy_id,
            name,
            description,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.real_property_transfer_code_type_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.name,
            OLD.description,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_valuations_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.valuations_history (
            valuation_id,
            public_id,
            legacy_id,
            valuation_date,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.valuation_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.valuation_date,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_parcel_valuations_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.parcel_valuations_history (
            parcel_valuation_id,
            parcel_id,
            valuation_id,
            market_value,
            assessed_value,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.parcel_valuation_id,
            OLD.parcel_id,
            OLD.valuation_id,
            OLD.market_value,
            OLD.assessed_value,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_improvement_valuations_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.improvement_valuations_history (
            improvement_valuation_id,
            improvement_id,
            valuation_id,
            market_value,
            assessed_value,
            legal_valid_range,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.improvement_valuation_id,
            OLD.improvement_id,
            OLD.valuation_id,
            OLD.market_value,
            OLD.assessed_value,
            OLD.legal_valid_range,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_neighborhood_definitions_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.neighborhood_definitions_history (
            neighborhood_definition_id,
            public_id,
            legacy_id,
            name,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.neighborhood_definition_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.name,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "record_neighborhoods_history" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger
  # Use the creator's role, as the caller shouldn't have insert privileges.
  # Every name in the body is schema-qualified, operators included, so the
  # caller's search_path can't redirect it (docs/history-function-hardening/spec.md).
  security = DEFINER

  as = <<-SQL
      DECLARE
        current_transaction_time pg_catalog.timestamptz := pg_catalog.now();
      BEGIN
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE' OR TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
          INSERT INTO core.neighborhoods_history (
            neighborhood_id,
            public_id,
            legacy_id,
            name,
            neighborhood_definition_id,
            system_valid_range,
            trace_id
          ) VALUES (
            OLD.neighborhood_id,
            OLD.public_id,
            OLD.legacy_id,
            OLD.name,
            OLD.neighborhood_definition_id,
            pg_catalog.tstzrange(OLD.system_updated_at, current_transaction_time, '[)'),
            OLD.trace_id
          );
        END IF;
          
        -- Safely route the return pointer
        IF (TG_OP OPERATOR(pg_catalog.=) 'UPDATE') THEN
            -- Ensures the record's system log is updated for the proper time
            NEW.system_updated_at = current_transaction_time;
            RETURN NEW;
        ELSIF (TG_OP OPERATOR(pg_catalog.=) 'DELETE') THEN
            RETURN OLD;
        END IF;
        
        RETURN NULL;
      END;
    SQL  
}

function "prevent_history_tampering" {
  schema = schema.core
  lang   = "plpgsql"
  return = trigger

  as = <<-SQL
    BEGIN
      RAISE EXCEPTION 'TAMPER ALERT: History tables are immutable, append-only ledgers. UPDATE, DELETE, and TRUNCATE operations are strictly forbidden.';
      RETURN NULL;
    END;
  SQL
}
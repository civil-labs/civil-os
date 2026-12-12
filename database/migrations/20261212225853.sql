-- Modify "affordance_types" table
ALTER TABLE "core"."affordance_types" ADD COLUMN "legacy_id" text NULL, ADD COLUMN "code" text NULL, ADD COLUMN "description" text NULL, ADD COLUMN "requires_zoning" boolean NOT NULL DEFAULT false;
-- Create index "idx_affordance_types_legacy_id" to table: "affordance_types"
CREATE UNIQUE INDEX "idx_affordance_types_legacy_id" ON "core"."affordance_types" ("legacy_id");
-- Create index "idx_affordance_types_name_unique" to table: "affordance_types"
CREATE UNIQUE INDEX "idx_affordance_types_name_unique" ON "core"."affordance_types" ((core.normalize_name(name)));
-- Create "check_affordance_type_requires_zoning" function
CREATE FUNCTION "core"."check_affordance_type_requires_zoning" () RETURNS trigger LANGUAGE plpgsql AS $$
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
$$;
-- Create trigger "check_affordance_types_requires_zoning"
CREATE TRIGGER "check_affordance_types_requires_zoning" BEFORE UPDATE ON "core"."affordance_types" FOR EACH ROW EXECUTE FUNCTION "core"."check_affordance_type_requires_zoning"();
-- Modify "parcel_affordances" table
ALTER TABLE "core"."parcel_affordances" DROP CONSTRAINT "chk_require_origin";
-- Create "check_affordance_requires_zoning" function
CREATE FUNCTION "core"."check_affordance_requires_zoning" () RETURNS trigger LANGUAGE plpgsql AS $$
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
$$;
-- Create trigger "check_parcel_affordances_requires_zoning"
CREATE TRIGGER "check_parcel_affordances_requires_zoning" BEFORE INSERT OR UPDATE ON "core"."parcel_affordances" FOR EACH ROW EXECUTE FUNCTION "core"."check_affordance_requires_zoning"();

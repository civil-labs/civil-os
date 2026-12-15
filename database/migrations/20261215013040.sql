-- Drop index "idx_neighborhood_definitions_name" from table: "neighborhood_definitions"
DROP INDEX "core"."idx_neighborhood_definitions_name";
-- Modify "neighborhood_definitions" table
ALTER TABLE "core"."neighborhood_definitions" DROP COLUMN "is_legal";
-- Create index "idx_neighborhood_definitions_name_unique" to table: "neighborhood_definitions"
CREATE UNIQUE INDEX "idx_neighborhood_definitions_name_unique" ON "core"."neighborhood_definitions" ((core.normalize_name(name)));
-- Modify "neighborhood_definitions_history" table
ALTER TABLE "core"."neighborhood_definitions_history" DROP COLUMN "is_legal";
-- Modify "neighborhoods_history" table
ALTER TABLE "core"."neighborhoods_history" ADD COLUMN "neighborhood_definition_id" bigint NULL;
-- Create "parcel_neighborhoods_history" table
CREATE TABLE "core"."parcel_neighborhoods_history" (
  "parcel_neighborhood_history_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "parcel_neighborhood_id" bigint NOT NULL,
  "parcel_id" bigint NOT NULL,
  "neighborhood_id" bigint NOT NULL,
  "neighborhood_definition_id" bigint NOT NULL,
  "legal_valid_range" tstzrange NOT NULL,
  "system_valid_range" tstzrange NOT NULL,
  "trace_id" character varying(32) NOT NULL,
  PRIMARY KEY ("parcel_neighborhood_history_id")
);
-- Create index "idx_parcel_neighborhoods_history_definition_id" to table: "parcel_neighborhoods_history"
CREATE INDEX "idx_parcel_neighborhoods_history_definition_id" ON "core"."parcel_neighborhoods_history" ("neighborhood_definition_id");
-- Create index "idx_parcel_neighborhoods_history_neighborhood_id" to table: "parcel_neighborhoods_history"
CREATE INDEX "idx_parcel_neighborhoods_history_neighborhood_id" ON "core"."parcel_neighborhoods_history" ("neighborhood_id");
-- Create index "idx_parcel_neighborhoods_history_parcel_id" to table: "parcel_neighborhoods_history"
CREATE INDEX "idx_parcel_neighborhoods_history_parcel_id" ON "core"."parcel_neighborhoods_history" ("parcel_id");
-- Create index "idx_parcel_neighborhoods_history_parcel_neighborhood_id" to table: "parcel_neighborhoods_history"
CREATE INDEX "idx_parcel_neighborhoods_history_parcel_neighborhood_id" ON "core"."parcel_neighborhoods_history" ("parcel_neighborhood_id");
-- Create "record_parcel_neighborhoods_history" function
CREATE FUNCTION "core"."record_parcel_neighborhoods_history" () RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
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
$$;
-- Drop index "idx_neighborhoods_name" from table: "neighborhoods"
DROP INDEX "core"."idx_neighborhoods_name";
-- Modify "neighborhoods" table
ALTER TABLE "core"."neighborhoods" ADD COLUMN "neighborhood_definition_id" bigint NOT NULL, ADD CONSTRAINT "fk_neighborhood_definition_id" FOREIGN KEY ("neighborhood_definition_id") REFERENCES "core"."neighborhood_definitions" ("neighborhood_definition_id") ON UPDATE NO ACTION ON DELETE RESTRICT;
-- Create index "idx_neighborhoods_definition_name_unique" to table: "neighborhoods"
CREATE UNIQUE INDEX "idx_neighborhoods_definition_name_unique" ON "core"."neighborhoods" ("neighborhood_definition_id", (core.normalize_name(name)));
-- Create index "idx_neighborhoods_id_definition_id" to table: "neighborhoods"
CREATE UNIQUE INDEX "idx_neighborhoods_id_definition_id" ON "core"."neighborhoods" ("neighborhood_id", "neighborhood_definition_id");
-- Create index "idx_neighborhoods_neighborhood_definition_id" to table: "neighborhoods"
CREATE INDEX "idx_neighborhoods_neighborhood_definition_id" ON "core"."neighborhoods" ("neighborhood_definition_id");
-- Create "parcel_neighborhoods" table
CREATE TABLE "core"."parcel_neighborhoods" (
  "parcel_neighborhood_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "parcel_id" bigint NOT NULL,
  "neighborhood_id" bigint NOT NULL,
  "neighborhood_definition_id" bigint NOT NULL,
  "legal_valid_range" tstzrange NOT NULL,
  "system_updated_at" timestamptz NOT NULL DEFAULT now(),
  "trace_id" character varying(32) NOT NULL,
  PRIMARY KEY ("parcel_neighborhood_id"),
  CONSTRAINT "no_overlapping_parcel_neighborhoods" EXCLUDE USING GIST ("parcel_id" WITH =, "neighborhood_definition_id" WITH =, "legal_valid_range" WITH &&),
  CONSTRAINT "fk_neighborhood_definition_id" FOREIGN KEY ("neighborhood_definition_id") REFERENCES "core"."neighborhood_definitions" ("neighborhood_definition_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "fk_neighborhood_id" FOREIGN KEY ("neighborhood_id", "neighborhood_definition_id") REFERENCES "core"."neighborhoods" ("neighborhood_id", "neighborhood_definition_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "fk_parcel_id" FOREIGN KEY ("parcel_id") REFERENCES "core"."parcels" ("parcel_id") ON UPDATE NO ACTION ON DELETE RESTRICT
);
-- Create index "idx_parcel_neighborhoods_definition_id" to table: "parcel_neighborhoods"
CREATE INDEX "idx_parcel_neighborhoods_definition_id" ON "core"."parcel_neighborhoods" ("neighborhood_definition_id");
-- Create index "idx_parcel_neighborhoods_neighborhood_id" to table: "parcel_neighborhoods"
CREATE INDEX "idx_parcel_neighborhoods_neighborhood_id" ON "core"."parcel_neighborhoods" ("neighborhood_id");
-- Create index "idx_parcel_neighborhoods_parcel_id" to table: "parcel_neighborhoods"
CREATE INDEX "idx_parcel_neighborhoods_parcel_id" ON "core"."parcel_neighborhoods" ("parcel_id");
-- Create trigger "record_parcel_neighborhoods_history"
CREATE TRIGGER "record_parcel_neighborhoods_history" BEFORE DELETE OR UPDATE ON "core"."parcel_neighborhoods" FOR EACH ROW EXECUTE FUNCTION "core"."record_parcel_neighborhoods_history"();
-- Create trigger "history_immutable"
CREATE TRIGGER "history_immutable" BEFORE DELETE OR TRUNCATE OR UPDATE ON "core"."parcel_neighborhoods_history" FOR EACH STATEMENT EXECUTE FUNCTION "core"."prevent_history_tampering"();
-- Modify "record_neighborhood_definitions_history" function
CREATE OR REPLACE FUNCTION "core"."record_neighborhood_definitions_history" () RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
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
$$;
-- Modify "record_neighborhoods_history" function
CREATE OR REPLACE FUNCTION "core"."record_neighborhoods_history" () RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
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
$$;

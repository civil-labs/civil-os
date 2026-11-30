-- Create "touch_system_updated_at" function
CREATE FUNCTION "core"."touch_system_updated_at" () RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.system_updated_at = now();
  RETURN NEW;
END;
$$;
-- Create trigger "touch_administrative_areas_system_updated_at"
CREATE TRIGGER "touch_administrative_areas_system_updated_at" BEFORE UPDATE ON "core"."administrative_areas" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Modify "countries" table
ALTER TABLE "core"."countries" ALTER COLUMN "country_id" SET GENERATED ALWAYS SET START WITH 1000 SET INCREMENT BY 1 RESTART;
-- Create index "idx_countries_code" to table: "countries"
CREATE UNIQUE INDEX "idx_countries_code" ON "core"."countries" ("code");
-- Set comment to table: "countries"
COMMENT ON TABLE "core"."countries" IS 'PR, GU, VI, AS and MP are also US administrative areas; addresses use either form (docs/countries-and-administrative-areas/spec.md)';
-- Create trigger "touch_countries_system_updated_at"
CREATE TRIGGER "touch_countries_system_updated_at" BEFORE UPDATE ON "core"."countries" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Create "country_names" table
CREATE TABLE "core"."country_names" (
  "country_name_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "public_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "name" character varying(200) NOT NULL,
  "country_id" bigint NOT NULL,
  "system_updated_at" timestamptz NOT NULL DEFAULT now(),
  "trace_id" character varying(32) NOT NULL,
  PRIMARY KEY ("country_name_id"),
  CONSTRAINT "fk_country_id" FOREIGN KEY ("country_id") REFERENCES "core"."countries" ("country_id") ON UPDATE NO ACTION ON DELETE CASCADE
);
-- Create index "idx_country_names_country_id" to table: "country_names"
CREATE INDEX "idx_country_names_country_id" ON "core"."country_names" ("country_id");
-- Create index "idx_country_names_normalized" to table: "country_names"
CREATE UNIQUE INDEX "idx_country_names_normalized" ON "core"."country_names" ((core.search_normalize((name)::text)));
-- Create index "idx_country_names_public_id" to table: "country_names"
CREATE UNIQUE INDEX "idx_country_names_public_id" ON "core"."country_names" ("public_id");
-- Set comment to table: "country_names"
COMMENT ON TABLE "core"."country_names" IS 'Names addresses use for a country, including its own; filled by loaders (docs/countries-and-administrative-areas/spec.md)';
-- Create trigger "touch_country_names_system_updated_at"
CREATE TRIGGER "touch_country_names_system_updated_at" BEFORE UPDATE ON "core"."country_names" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Modify "administrative_areas" table
ALTER TABLE "core"."administrative_areas" ALTER COLUMN "administrative_area_id" SET GENERATED ALWAYS SET START WITH 10000 SET INCREMENT BY 1 RESTART, ADD COLUMN "country_id" bigint NULL, ADD CONSTRAINT "fk_country_id" FOREIGN KEY ("country_id") REFERENCES "core"."countries" ("country_id") ON UPDATE NO ACTION ON DELETE RESTRICT;
-- Create index "idx_administrative_areas_country_id" to table: "administrative_areas"
CREATE INDEX "idx_administrative_areas_country_id" ON "core"."administrative_areas" ("country_id");
-- Create index "idx_administrative_areas_country_id_code" to table: "administrative_areas"
CREATE UNIQUE INDEX "idx_administrative_areas_country_id_code" ON "core"."administrative_areas" ("country_id", "code") NULLS NOT DISTINCT;
-- Set comment to table: "administrative_areas"
COMMENT ON TABLE "core"."administrative_areas" IS 'PR, GU, VI, AS and MP are also countries; addresses use either form (docs/countries-and-administrative-areas/spec.md)';

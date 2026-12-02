-- Drop index "idx_administrative_areas_country_id" from table: "administrative_areas"
DROP INDEX "core"."idx_administrative_areas_country_id";
-- Modify "administrative_areas" table
ALTER TABLE "core"."administrative_areas" ALTER COLUMN "country_id" SET NOT NULL;
-- Create index "idx_administrative_areas_country_id_administrative_area_id" to table: "administrative_areas"
CREATE UNIQUE INDEX "idx_administrative_areas_country_id_administrative_area_id" ON "core"."administrative_areas" ("country_id", "administrative_area_id");
-- Modify "address_attributes" table
ALTER TABLE "core"."address_attributes" ADD CONSTRAINT "chk_address_attributes_area_needs_country" CHECK ((administrative_area_id IS NULL) OR (country_id IS NOT NULL)), ADD CONSTRAINT "fk_country_id_administrative_area_id" FOREIGN KEY ("country_id", "administrative_area_id") REFERENCES "core"."administrative_areas" ("country_id", "administrative_area_id") ON UPDATE NO ACTION ON DELETE RESTRICT DEFERRABLE;

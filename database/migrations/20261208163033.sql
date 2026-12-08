-- Drop index "idx_land_use_types_name" from table: "land_use_types"
DROP INDEX "core"."idx_land_use_types_name";
-- Create index "idx_land_use_types_name_unique" to table: "land_use_types"
CREATE UNIQUE INDEX "idx_land_use_types_name_unique" ON "core"."land_use_types" ((core.normalize_name(name)));
-- Drop index "idx_land_uses_name" from table: "land_uses"
DROP INDEX "core"."idx_land_uses_name";
-- Create index "idx_land_uses_name_unique" to table: "land_uses"
CREATE UNIQUE INDEX "idx_land_uses_name_unique" ON "core"."land_uses" ((core.normalize_name(name)));

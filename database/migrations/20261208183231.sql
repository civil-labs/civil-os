-- Drop index "idx_improvement_types_name" from table: "improvement_types"
DROP INDEX "core"."idx_improvement_types_name";
-- Create index "idx_improvement_types_name_unique" to table: "improvement_types"
CREATE UNIQUE INDEX "idx_improvement_types_name_unique" ON "core"."improvement_types" ((core.normalize_name(name)));

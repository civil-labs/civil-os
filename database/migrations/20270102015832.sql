-- Create "modeling_runs" table
CREATE TABLE "real_property_assessment"."modeling_runs" (
  "modeling_run_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "public_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "modeling_dataset_id" bigint NOT NULL,
  "revises_id" bigint NULL,
  "value_kind" text NOT NULL,
  "property_run_id" bigint NULL,
  "land_method" text NULL,
  "land_method_description" text NULL,
  "valuation_date" date NOT NULL,
  "format_version" text NOT NULL,
  "tool_name" text NOT NULL,
  "tool_version" text NOT NULL,
  "notes" text NULL,
  "operation_id" uuid NOT NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "system_updated_at" timestamptz NOT NULL DEFAULT now(),
  "trace_id" character varying(32) NOT NULL,
  PRIMARY KEY ("modeling_run_id"),
  CONSTRAINT "fk_modeling_dataset_id" FOREIGN KEY ("modeling_dataset_id") REFERENCES "real_property_assessment"."modeling_datasets" ("modeling_dataset_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "fk_property_run_id" FOREIGN KEY ("property_run_id") REFERENCES "real_property_assessment"."modeling_runs" ("modeling_run_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "fk_revises_id" FOREIGN KEY ("revises_id") REFERENCES "real_property_assessment"."modeling_runs" ("modeling_run_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "chk_modeling_runs_format_version" CHECK (format_version ~ '^[0-9]+\.[0-9]+$'::text),
  CONSTRAINT "chk_modeling_runs_land_method" CHECK ((value_kind = 'land'::text) = (land_method IS NOT NULL)),
  CONSTRAINT "chk_modeling_runs_land_method_description" CHECK (((land_method IS NOT NULL) OR (land_method_description IS NULL)) AND ((land_method <> ALL (ARRAY['allocation'::text, 'other'::text])) OR (land_method_description IS NOT NULL))),
  CONSTRAINT "chk_modeling_runs_land_method_values" CHECK (land_method = ANY (ARRAY['vacant_sales'::text, 'buildings_zeroed'::text, 'residual'::text, 'allocation'::text, 'other'::text])),
  CONSTRAINT "chk_modeling_runs_property_run" CHECK ((property_run_id IS NULL) OR (value_kind = 'land'::text)),
  CONSTRAINT "chk_modeling_runs_value_kind" CHECK (value_kind = ANY (ARRAY['property'::text, 'land'::text]))
);
-- Create index "idx_modeling_runs_dataset_list" to table: "modeling_runs"
CREATE INDEX "idx_modeling_runs_dataset_list" ON "real_property_assessment"."modeling_runs" ("modeling_dataset_id", "created_at" DESC, "modeling_run_id" DESC);
-- Create index "idx_modeling_runs_list" to table: "modeling_runs"
CREATE INDEX "idx_modeling_runs_list" ON "real_property_assessment"."modeling_runs" ("created_at" DESC, "modeling_run_id" DESC);
-- Create index "idx_modeling_runs_operation_id" to table: "modeling_runs"
CREATE UNIQUE INDEX "idx_modeling_runs_operation_id" ON "real_property_assessment"."modeling_runs" ("operation_id");
-- Create index "idx_modeling_runs_public_id" to table: "modeling_runs"
CREATE UNIQUE INDEX "idx_modeling_runs_public_id" ON "real_property_assessment"."modeling_runs" ("public_id");
-- Create "modeling_run_files" table
CREATE TABLE "real_property_assessment"."modeling_run_files" (
  "modeling_run_file_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "public_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "modeling_run_id" bigint NULL,
  "name" text NULL,
  "row_count" bigint NULL,
  "object_key" text NULL,
  "status" text NOT NULL,
  "size_bytes" bigint NOT NULL,
  "checksum_algorithm" text NOT NULL,
  "checksum" bytea NOT NULL,
  "content_type" text NOT NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "recorded_at" timestamptz NULL,
  "system_updated_at" timestamptz NOT NULL DEFAULT now(),
  "trace_id" character varying(32) NOT NULL,
  PRIMARY KEY ("modeling_run_file_id"),
  CONSTRAINT "fk_modeling_run_id" FOREIGN KEY ("modeling_run_id") REFERENCES "real_property_assessment"."modeling_runs" ("modeling_run_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "chk_modeling_run_files_recorded" CHECK ((status <> 'recorded'::text) OR ((modeling_run_id IS NOT NULL) AND (name IS NOT NULL))),
  CONSTRAINT "chk_modeling_run_files_size" CHECK (size_bytes > 0),
  CONSTRAINT "chk_modeling_run_files_status" CHECK (((status = 'recorded'::text) = (object_key IS NOT NULL)) AND ((status = 'recorded'::text) = (recorded_at IS NOT NULL))),
  CONSTRAINT "chk_modeling_run_files_status_values" CHECK (status = ANY (ARRAY['pending'::text, 'recorded'::text]))
);
-- Create index "idx_modeling_run_files_object_key" to table: "modeling_run_files"
CREATE UNIQUE INDEX "idx_modeling_run_files_object_key" ON "real_property_assessment"."modeling_run_files" ("object_key");
-- Create index "idx_modeling_run_files_public_id" to table: "modeling_run_files"
CREATE UNIQUE INDEX "idx_modeling_run_files_public_id" ON "real_property_assessment"."modeling_run_files" ("public_id");
-- Create index "idx_modeling_run_files_run_name" to table: "modeling_run_files"
CREATE UNIQUE INDEX "idx_modeling_run_files_run_name" ON "real_property_assessment"."modeling_run_files" ("modeling_run_id", "name");
-- Create trigger "touch_modeling_run_files_system_updated_at"
CREATE TRIGGER "touch_modeling_run_files_system_updated_at" BEFORE UPDATE ON "real_property_assessment"."modeling_run_files" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Create trigger "touch_modeling_runs_system_updated_at"
CREATE TRIGGER "touch_modeling_runs_system_updated_at" BEFORE UPDATE ON "real_property_assessment"."modeling_runs" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Create "modeling_run_model_groups" table
CREATE TABLE "real_property_assessment"."modeling_run_model_groups" (
  "modeling_run_model_group_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "public_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "modeling_run_id" bigint NOT NULL,
  "position" integer NOT NULL,
  "group_key" text NOT NULL,
  "name" text NOT NULL,
  "models" text[] NOT NULL,
  "ensemble" text NULL,
  "ensemble_description" text NULL,
  "parcel_count" bigint NOT NULL,
  "negative_value_count" bigint NOT NULL,
  "sale_count" bigint NOT NULL,
  "parcel_largest_gap_ratio" double precision NULL,
  "parcel_rows_off_count" bigint NULL,
  "sale_largest_gap_ratio" double precision NULL,
  "sale_rows_off_count" bigint NULL,
  PRIMARY KEY ("modeling_run_model_group_id"),
  CONSTRAINT "fk_modeling_run_id" FOREIGN KEY ("modeling_run_id") REFERENCES "real_property_assessment"."modeling_runs" ("modeling_run_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "chk_modeling_run_model_groups_counts" CHECK (("position" >= 0) AND (parcel_count > 0) AND (sale_count >= 0) AND ((negative_value_count >= 0) AND (negative_value_count <= parcel_count))),
  CONSTRAINT "chk_modeling_run_model_groups_ensemble" CHECK ((cardinality(models) > 1) = (ensemble IS NOT NULL)),
  CONSTRAINT "chk_modeling_run_model_groups_ensemble_description" CHECK (((ensemble IS NOT NULL) OR (ensemble_description IS NULL)) AND ((ensemble <> 'other'::text) OR (ensemble_description IS NOT NULL))),
  CONSTRAINT "chk_modeling_run_model_groups_ensemble_values" CHECK (ensemble = ANY (ARRAY['median'::text, 'mean'::text, 'local'::text, 'other'::text])),
  CONSTRAINT "chk_modeling_run_model_groups_models" CHECK ((cardinality(models) > 0) AND (array_position(models, NULL::text) IS NULL)),
  CONSTRAINT "chk_modeling_run_model_groups_parcel_gaps" CHECK (((parcel_largest_gap_ratio IS NULL) = (parcel_rows_off_count IS NULL)) AND (parcel_largest_gap_ratio >= (0)::double precision) AND ((parcel_rows_off_count >= 0) AND (parcel_rows_off_count <= parcel_count))),
  CONSTRAINT "chk_modeling_run_model_groups_sale_gaps" CHECK (((sale_largest_gap_ratio IS NULL) = (sale_rows_off_count IS NULL)) AND (sale_largest_gap_ratio >= (0)::double precision) AND ((sale_rows_off_count >= 0) AND (sale_rows_off_count <= sale_count)))
);
-- Create index "idx_modeling_run_model_groups_public_id" to table: "modeling_run_model_groups"
CREATE UNIQUE INDEX "idx_modeling_run_model_groups_public_id" ON "real_property_assessment"."modeling_run_model_groups" ("public_id");
-- Create index "idx_modeling_run_model_groups_run_key" to table: "modeling_run_model_groups"
CREATE UNIQUE INDEX "idx_modeling_run_model_groups_run_key" ON "real_property_assessment"."modeling_run_model_groups" ("modeling_run_id", "group_key");
-- Create index "idx_modeling_run_model_groups_run_position" to table: "modeling_run_model_groups"
CREATE UNIQUE INDEX "idx_modeling_run_model_groups_run_position" ON "real_property_assessment"."modeling_run_model_groups" ("modeling_run_id", "position");

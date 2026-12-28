-- Add new schema named "real_property_assessment"
CREATE SCHEMA "real_property_assessment";
-- Set comment to schema: "real_property_assessment"
COMMENT ON SCHEMA "real_property_assessment" IS 'schema for the real property assessment module';
-- Create "modeling_datasets" table
CREATE TABLE "real_property_assessment"."modeling_datasets" (
  "modeling_dataset_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "public_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "legal_as_of" timestamptz NOT NULL,
  "sales_since" timestamptz NOT NULL,
  "transfer_code_ids" uuid[] NULL,
  "valuation_id" uuid NULL,
  "read_at" timestamptz NOT NULL,
  "schema_version" text NOT NULL,
  "operation_id" uuid NOT NULL,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "system_updated_at" timestamptz NOT NULL DEFAULT now(),
  "trace_id" character varying(32) NOT NULL,
  PRIMARY KEY ("modeling_dataset_id"),
  CONSTRAINT "chk_modeling_datasets_sales_since" CHECK (sales_since <= legal_as_of),
  CONSTRAINT "chk_modeling_datasets_schema_version" CHECK (schema_version ~ '^[0-9]+\.[0-9]+$'::text),
  CONSTRAINT "chk_modeling_datasets_transfer_code_ids" CHECK ((cardinality(transfer_code_ids) > 0) AND (array_position(transfer_code_ids, NULL::uuid) IS NULL))
);
-- Create index "idx_modeling_datasets_list" to table: "modeling_datasets"
CREATE INDEX "idx_modeling_datasets_list" ON "real_property_assessment"."modeling_datasets" ("created_at" DESC, "modeling_dataset_id" DESC);
-- Create index "idx_modeling_datasets_operation_id" to table: "modeling_datasets"
CREATE UNIQUE INDEX "idx_modeling_datasets_operation_id" ON "real_property_assessment"."modeling_datasets" ("operation_id");
-- Create index "idx_modeling_datasets_public_id" to table: "modeling_datasets"
CREATE UNIQUE INDEX "idx_modeling_datasets_public_id" ON "real_property_assessment"."modeling_datasets" ("public_id");
-- Create "modeling_dataset_files" table
CREATE TABLE "real_property_assessment"."modeling_dataset_files" (
  "modeling_dataset_file_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "public_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "modeling_dataset_id" bigint NOT NULL,
  "name" text NOT NULL,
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
  PRIMARY KEY ("modeling_dataset_file_id"),
  CONSTRAINT "fk_modeling_dataset_id" FOREIGN KEY ("modeling_dataset_id") REFERENCES "real_property_assessment"."modeling_datasets" ("modeling_dataset_id") ON UPDATE NO ACTION ON DELETE RESTRICT,
  CONSTRAINT "chk_modeling_dataset_files_size" CHECK (size_bytes > 0),
  CONSTRAINT "chk_modeling_dataset_files_status" CHECK (((status = 'recorded'::text) = (object_key IS NOT NULL)) AND ((status = 'recorded'::text) = (recorded_at IS NOT NULL))),
  CONSTRAINT "chk_modeling_dataset_files_status_values" CHECK (status = ANY (ARRAY['pending'::text, 'recorded'::text]))
);
-- Create index "idx_modeling_dataset_files_dataset_name" to table: "modeling_dataset_files"
CREATE UNIQUE INDEX "idx_modeling_dataset_files_dataset_name" ON "real_property_assessment"."modeling_dataset_files" ("modeling_dataset_id", "name");
-- Create index "idx_modeling_dataset_files_object_key" to table: "modeling_dataset_files"
CREATE UNIQUE INDEX "idx_modeling_dataset_files_object_key" ON "real_property_assessment"."modeling_dataset_files" ("object_key");
-- Create index "idx_modeling_dataset_files_public_id" to table: "modeling_dataset_files"
CREATE UNIQUE INDEX "idx_modeling_dataset_files_public_id" ON "real_property_assessment"."modeling_dataset_files" ("public_id");
-- Create trigger "touch_modeling_dataset_files_system_updated_at"
CREATE TRIGGER "touch_modeling_dataset_files_system_updated_at" BEFORE UPDATE ON "real_property_assessment"."modeling_dataset_files" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Create trigger "touch_modeling_datasets_system_updated_at"
CREATE TRIGGER "touch_modeling_datasets_system_updated_at" BEFORE UPDATE ON "real_property_assessment"."modeling_datasets" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();

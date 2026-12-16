-- Add new schema named "jobs"
CREATE SCHEMA "jobs";
-- Set comment to schema: "jobs"
COMMENT ON SCHEMA "jobs" IS 'schema for the batch job queue';
-- Create "operations" table
CREATE TABLE "jobs"."operations" (
  "operation_id" bigint NOT NULL GENERATED ALWAYS AS IDENTITY,
  "public_id" uuid NOT NULL DEFAULT gen_random_uuid(),
  "module" text NOT NULL,
  "kind" text NOT NULL,
  "state" text NOT NULL,
  "request" bytea NULL,
  "response" bytea NULL,
  "error" bytea NULL,
  "progress_done" bigint NULL,
  "progress_total" bigint NULL,
  "attempt" integer NOT NULL DEFAULT 0,
  "max_attempts" integer NOT NULL,
  "run_after" timestamptz NOT NULL DEFAULT now(),
  "lease_owner" text NULL,
  "lease_expires_at" timestamptz NULL,
  "cancel_requested_at" timestamptz NULL,
  "concurrency_key" text NULL,
  "periodic" boolean NOT NULL DEFAULT false,
  "created_at" timestamptz NOT NULL DEFAULT now(),
  "started_at" timestamptz NULL,
  "ended_at" timestamptz NULL,
  "system_updated_at" timestamptz NOT NULL DEFAULT now(),
  "trace_id" character varying(32) NOT NULL,
  PRIMARY KEY ("operation_id"),
  CONSTRAINT "chk_operations_ended" CHECK ((state = ANY (ARRAY['succeeded'::text, 'failed'::text, 'cancelled'::text])) = (ended_at IS NOT NULL)),
  CONSTRAINT "chk_operations_error" CHECK ((error IS NULL) OR (state = ANY (ARRAY['failed'::text, 'cancelled'::text]))),
  CONSTRAINT "chk_operations_lease" CHECK (((state = 'running'::text) = (lease_owner IS NOT NULL)) AND ((state = 'running'::text) = (lease_expires_at IS NOT NULL))),
  CONSTRAINT "chk_operations_response" CHECK ((response IS NULL) OR (state = 'succeeded'::text)),
  CONSTRAINT "chk_operations_state" CHECK (state = ANY (ARRAY['queued'::text, 'running'::text, 'succeeded'::text, 'failed'::text, 'cancelled'::text]))
);
-- Create index "idx_operations_claim" to table: "operations"
CREATE INDEX "idx_operations_claim" ON "jobs"."operations" ("module", "run_after") WHERE (state = 'queued'::text);
-- Create index "idx_operations_ended" to table: "operations"
CREATE INDEX "idx_operations_ended" ON "jobs"."operations" ("ended_at") WHERE (ended_at IS NOT NULL);
-- Create index "idx_operations_kind_list" to table: "operations"
CREATE INDEX "idx_operations_kind_list" ON "jobs"."operations" ("kind", "created_at" DESC, "operation_id" DESC);
-- Create index "idx_operations_lease" to table: "operations"
CREATE INDEX "idx_operations_lease" ON "jobs"."operations" ("lease_expires_at") WHERE (state = 'running'::text);
-- Create index "idx_operations_list" to table: "operations"
CREATE INDEX "idx_operations_list" ON "jobs"."operations" ("created_at" DESC, "operation_id" DESC);
-- Create index "idx_operations_live_periodic" to table: "operations"
CREATE UNIQUE INDEX "idx_operations_live_periodic" ON "jobs"."operations" ("kind") WHERE (periodic AND (state = ANY (ARRAY['queued'::text, 'running'::text])));
-- Create index "idx_operations_public_id" to table: "operations"
CREATE UNIQUE INDEX "idx_operations_public_id" ON "jobs"."operations" ("public_id");
-- Create index "idx_operations_running_key" to table: "operations"
CREATE UNIQUE INDEX "idx_operations_running_key" ON "jobs"."operations" ("concurrency_key") WHERE (state = 'running'::text);
-- Create trigger "touch_operations_system_updated_at"
CREATE TRIGGER "touch_operations_system_updated_at" BEFORE UPDATE ON "jobs"."operations" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();

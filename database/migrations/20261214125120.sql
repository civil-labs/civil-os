-- Modify "party_attributes" table
ALTER TABLE "core"."party_attributes" ALTER COLUMN "address_id" DROP NOT NULL;
-- Modify "party_attributes_history" table
ALTER TABLE "core"."party_attributes_history" ALTER COLUMN "address_id" DROP NOT NULL;

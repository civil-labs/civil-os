-- Create trigger "touch_affordance_types_system_updated_at"
CREATE TRIGGER "touch_affordance_types_system_updated_at" BEFORE UPDATE ON "core"."affordance_types" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Create trigger "touch_improvement_types_system_updated_at"
CREATE TRIGGER "touch_improvement_types_system_updated_at" BEFORE UPDATE ON "core"."improvement_types" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Create trigger "touch_land_use_types_system_updated_at"
CREATE TRIGGER "touch_land_use_types_system_updated_at" BEFORE UPDATE ON "core"."land_use_types" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();
-- Create trigger "touch_land_uses_system_updated_at"
CREATE TRIGGER "touch_land_uses_system_updated_at" BEFORE UPDATE ON "core"."land_uses" FOR EACH ROW EXECUTE FUNCTION "core"."touch_system_updated_at"();

-- migrate:up
-- A write of a link asks which rules, or overrides of them, read ports. Only a
-- binding with criteria of its own can say so, and most have none (#4411).
CREATE INDEX IF NOT EXISTS component_event_rule_binding_override_idx
    ON public.component_event_rule_binding (rule_id) WHERE fire_criteria IS NOT NULL OR clear_criteria IS NOT NULL;

-- migrate:down
DROP INDEX IF EXISTS public.component_event_rule_binding_override_idx;

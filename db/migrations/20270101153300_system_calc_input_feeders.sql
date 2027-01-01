-- migrate:up

-- The components that last gave each input of a calc rule its value, by input name
-- (#4546). An input with no value, fed by a component the system no longer reads, was
-- removed. Kept for a system's rules only. Null is not known.
ALTER TABLE public.component_calc_rule_state ADD COLUMN IF NOT EXISTS fed_by jsonb;
ALTER TABLE public.system_calc_rule_state ADD COLUMN IF NOT EXISTS fed_by jsonb;

-- migrate:down

ALTER TABLE public.system_calc_rule_state DROP COLUMN IF EXISTS fed_by;
ALTER TABLE public.component_calc_rule_state DROP COLUMN IF EXISTS fed_by;

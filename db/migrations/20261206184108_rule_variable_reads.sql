-- migrate:up
-- #3224, #3255: a rule's criteria read cascaded variables (var["<name>"]).
-- Which variables each rule's own criteria read (binding_id null), and each
-- binding's overriding criteria (binding_id set), recorded at save, so a
-- variable write finds the rules to evaluate again with one indexed probe on
-- the name. No backfill: criteria stored before this migration could not
-- read var, which nothing bound.

CREATE TABLE IF NOT EXISTS public.component_event_rule_variable_read (
    rule_id uuid NOT NULL REFERENCES public.component_event_rule(id) ON DELETE CASCADE,
    binding_id uuid REFERENCES public.component_event_rule_binding(id) ON DELETE CASCADE,
    variable_name text NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS component_event_rule_variable_read_entry_key
    ON public.component_event_rule_variable_read (rule_id, binding_id, variable_name) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS component_event_rule_variable_read_name_idx
    ON public.component_event_rule_variable_read (variable_name);
CREATE INDEX IF NOT EXISTS component_event_rule_variable_read_binding_idx
    ON public.component_event_rule_variable_read (binding_id) WHERE binding_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS public.system_event_rule_variable_read (
    rule_id uuid NOT NULL REFERENCES public.system_event_rule(id) ON DELETE CASCADE,
    binding_id uuid REFERENCES public.system_event_rule_binding(id) ON DELETE CASCADE,
    variable_name text NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS system_event_rule_variable_read_entry_key
    ON public.system_event_rule_variable_read (rule_id, binding_id, variable_name) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS system_event_rule_variable_read_name_idx
    ON public.system_event_rule_variable_read (variable_name);
CREATE INDEX IF NOT EXISTS system_event_rule_variable_read_binding_idx
    ON public.system_event_rule_variable_read (binding_id) WHERE binding_id IS NOT NULL;

-- migrate:down
DROP TABLE IF EXISTS public.system_event_rule_variable_read;
DROP TABLE IF EXISTS public.component_event_rule_variable_read;

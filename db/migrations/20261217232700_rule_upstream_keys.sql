-- migrate:up
-- #3634: what a rule and its bindings read through relationships, kept on the
-- rule's row as one value: each key with its lane and, for a property, its data
-- type. Finding the rules on a landing's keys reads it with the rule, so the
-- read index (component_event_rule_upstream_read) is not looked in for each
-- rule. Null for a rule that reads nothing this way, which is nearly every
-- rule, and the index holds only the others. No backfill: the read index came
-- in the migration before this one, with no release between them.

ALTER TABLE public.component_event_rule ADD COLUMN IF NOT EXISTS upstream_keys jsonb;
CREATE INDEX IF NOT EXISTS component_event_rule_upstream_keys_idx
    ON public.component_event_rule USING gin (upstream_keys) WHERE upstream_keys IS NOT NULL;

-- migrate:down
DROP INDEX IF EXISTS public.component_event_rule_upstream_keys_idx;
ALTER TABLE public.component_event_rule DROP COLUMN IF EXISTS upstream_keys;

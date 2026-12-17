-- migrate:up
-- #3634: a rule's criteria read a value of another component through a
-- relationship (upstream.power["outlet-current"]). Which values each rule's own
-- criteria read (binding_id null), and each binding's overriding criteria
-- (binding_id set), recorded when the rule is saved, so a new value on the
-- upstream finds the rules to evaluate with one indexed look by key. The lane
-- is where the key's values are kept: property or metric. No backfill: criteria
-- stored before this migration could not read through a relationship.

CREATE TABLE IF NOT EXISTS public.component_event_rule_upstream_read (
    rule_id uuid NOT NULL REFERENCES public.component_event_rule(id) ON DELETE CASCADE,
    binding_id uuid REFERENCES public.component_event_rule_binding(id) ON DELETE CASCADE,
    relationship_type text NOT NULL,
    key text NOT NULL,
    lane text NOT NULL,
    CONSTRAINT component_event_rule_upstream_read_lane_check CHECK (lane = ANY (ARRAY['property'::text, 'metric'::text]))
);
CREATE UNIQUE INDEX IF NOT EXISTS component_event_rule_upstream_read_entry_key
    ON public.component_event_rule_upstream_read (rule_id, binding_id, relationship_type, key) NULLS NOT DISTINCT;
CREATE INDEX IF NOT EXISTS component_event_rule_upstream_read_key_idx
    ON public.component_event_rule_upstream_read (key);
CREATE INDEX IF NOT EXISTS component_event_rule_upstream_read_binding_idx
    ON public.component_event_rule_upstream_read (binding_id) WHERE binding_id IS NOT NULL;

-- A due mark whose series must be evaluated though none of its own samples is
-- new: a value its rules read through a relationship changed, or the
-- relationship did. The mark's ts stays the series' own newest sample landed.
ALTER TABLE public.component_event_due ADD COLUMN IF NOT EXISTS upstream_moved boolean NOT NULL DEFAULT false;

-- migrate:down
ALTER TABLE public.component_event_due DROP COLUMN IF EXISTS upstream_moved;
DROP TABLE IF EXISTS public.component_event_rule_upstream_read;

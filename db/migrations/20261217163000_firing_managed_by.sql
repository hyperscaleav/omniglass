-- migrate:up

-- #3633: a firing records the managing components the values holding it came
-- through. managed_by is the ids of those components, sorted and with no
-- repeat. An empty list names no managing component: the component reported its
-- own values, or none of the values that fire the rule came through one.
-- It is an array, not a child table, so a firing that opens or changes writes
-- one row and never a second statement. An id has no foreign key: a deleted
-- service is dropped from the list by the sweep, and every read joins the
-- component table, so an id that has not been dropped yet reads as nothing.
-- The alarm keeps a copy, so a closed alarm still says what its values came through.
ALTER TABLE public.component_event_rule_firing ADD COLUMN IF NOT EXISTS managed_by uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE public.system_event_rule_firing ADD COLUMN IF NOT EXISTS managed_by uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS managed_by uuid[] NOT NULL DEFAULT '{}';

-- The sweep finds the open ones that name a service, to drop a service that no
-- longer manages. Almost none do, so these stay tiny.
CREATE INDEX IF NOT EXISTS component_event_rule_firing_managed_idx ON public.component_event_rule_firing (rule_id)
    WHERE managed_by <> '{}';
CREATE INDEX IF NOT EXISTS system_event_rule_firing_managed_idx ON public.system_event_rule_firing (rule_id)
    WHERE managed_by <> '{}';
CREATE INDEX IF NOT EXISTS alarm_open_managed_idx ON public.alarm (id)
    WHERE cleared_at IS NULL AND managed_by <> '{}';

-- migrate:down

DROP INDEX IF EXISTS public.alarm_open_managed_idx;
DROP INDEX IF EXISTS public.system_event_rule_firing_managed_idx;
DROP INDEX IF EXISTS public.component_event_rule_firing_managed_idx;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS managed_by;
ALTER TABLE public.system_event_rule_firing DROP COLUMN IF EXISTS managed_by;
ALTER TABLE public.component_event_rule_firing DROP COLUMN IF EXISTS managed_by;

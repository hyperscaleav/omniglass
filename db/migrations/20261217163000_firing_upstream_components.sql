-- migrate:up

-- #3633: a firing records the components the values holding it came through,
-- each of which manages or schedules the firing's owner. upstream_component_ids
-- is the ids of those components, sorted and with no repeat. An empty list
-- names none: the component reported its
-- own values, or none of the values that fire the rule came through one.
-- It is an array, not a child table, so a firing that opens or changes writes
-- one row and never a second statement. An id has no foreign key: a deleted
-- service is dropped from the list by the sweep, and every read joins the
-- component table, so an id that has not been dropped yet reads as nothing.
-- The alarm keeps a copy, so a closed alarm still says what its values came through.
ALTER TABLE public.component_event_rule_firing ADD COLUMN IF NOT EXISTS upstream_component_ids uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE public.system_event_rule_firing ADD COLUMN IF NOT EXISTS upstream_component_ids uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS upstream_component_ids uuid[] NOT NULL DEFAULT '{}';

-- The sweep finds the open ones that name a service, to drop a service that no
-- longer manages. Almost none do, so these stay tiny.
CREATE INDEX IF NOT EXISTS component_event_rule_firing_upstream_idx ON public.component_event_rule_firing (rule_id)
    WHERE upstream_component_ids <> '{}';
CREATE INDEX IF NOT EXISTS system_event_rule_firing_upstream_idx ON public.system_event_rule_firing (rule_id)
    WHERE upstream_component_ids <> '{}';
CREATE INDEX IF NOT EXISTS alarm_open_upstream_idx ON public.alarm (id)
    WHERE cleared_at IS NULL AND upstream_component_ids <> '{}';

-- migrate:down

DROP INDEX IF EXISTS public.alarm_open_upstream_idx;
DROP INDEX IF EXISTS public.system_event_rule_firing_upstream_idx;
DROP INDEX IF EXISTS public.component_event_rule_firing_upstream_idx;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS upstream_component_ids;
ALTER TABLE public.system_event_rule_firing DROP COLUMN IF EXISTS upstream_component_ids;
ALTER TABLE public.component_event_rule_firing DROP COLUMN IF EXISTS upstream_component_ids;

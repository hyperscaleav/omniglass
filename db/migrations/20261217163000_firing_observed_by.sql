-- migrate:up

-- #3633: a firing records the services that observed the values holding it.
-- observed_by is the ids of those observing components, sorted and with no
-- repeat. An empty list means no service is named: the component reported its
-- own values, or none of the values that fire the rule came through a service.
-- It is an array, not a child table, so a firing that opens or changes writes
-- one row and never a second statement. An id has no foreign key: a deleted
-- service is dropped from the list by the sweep, and every read joins the
-- component table, so an id that has not been dropped yet reads as nothing.
-- The alarm keeps a copy, so a closed alarm still says which services said so.
ALTER TABLE public.component_event_rule_firing ADD COLUMN IF NOT EXISTS observed_by uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE public.system_event_rule_firing ADD COLUMN IF NOT EXISTS observed_by uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS observed_by uuid[] NOT NULL DEFAULT '{}';

-- The sweep finds the open ones that name a service, to drop a service that no
-- longer observes. Almost none do, so these stay tiny.
CREATE INDEX IF NOT EXISTS component_event_rule_firing_observed_idx ON public.component_event_rule_firing (rule_id)
    WHERE observed_by <> '{}';
CREATE INDEX IF NOT EXISTS system_event_rule_firing_observed_idx ON public.system_event_rule_firing (rule_id)
    WHERE observed_by <> '{}';
CREATE INDEX IF NOT EXISTS alarm_open_observed_idx ON public.alarm (id)
    WHERE cleared_at IS NULL AND observed_by <> '{}';

-- migrate:down

DROP INDEX IF EXISTS public.alarm_open_observed_idx;
DROP INDEX IF EXISTS public.system_event_rule_firing_observed_idx;
DROP INDEX IF EXISTS public.component_event_rule_firing_observed_idx;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS observed_by;
ALTER TABLE public.system_event_rule_firing DROP COLUMN IF EXISTS observed_by;
ALTER TABLE public.component_event_rule_firing DROP COLUMN IF EXISTS observed_by;

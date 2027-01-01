-- migrate:up

-- A correlation rule lists the events on each side (#4591, ADR-4591): events and
-- related_events are JSON arrays, each entry an event with the settings that are
-- about it. Any entry of one pairs with any entry of the other. same_port moves
-- from the rule to the entries of the side on the component depended on: the
-- related events on side upstream, the events on side downstream.
ALTER TABLE public.correlation_rule
    ADD COLUMN IF NOT EXISTS events jsonb,
    ADD COLUMN IF NOT EXISTS related_events jsonb;
ALTER TABLE public.past_correlation_rule
    ADD COLUMN IF NOT EXISTS events jsonb,
    ADD COLUMN IF NOT EXISTS related_events jsonb;

-- The pair of values a grouped alarm was linked by: its own, and the one the rule
-- looked for at the other end of the relationship.
ALTER TABLE public.alarm
    ADD COLUMN IF NOT EXISTS cause_event_key text,
    ADD COLUMN IF NOT EXISTS cause_related_key text;

-- Saved rules, their earlier forms and the alarms they grouped are carried over.
-- The alarms first: a rule names one event on each side until this ran. An alarm
-- keeps a pair only where the two values are the ones it and its cause are about:
-- a rule changed since may name others, and no form of it may be kept. An alarm
-- whose rule has since been deleted and forgotten keeps no pair either.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
      WHERE table_schema = 'public' AND table_name = 'correlation_rule' AND column_name = 'event_sample_key') THEN
    UPDATE public.alarm a SET (cause_event_key, cause_related_key) = (
        SELECT f.event_sample_key, f.related_sample_key FROM (
            SELECT p.event_sample_key, p.related_sample_key, 0 AS place FROM public.past_correlation_rule p
              WHERE p.rule_id = a.correlation_rule_id AND NOT p.included
                AND coalesce(a.correlation_version, 0) >= p.since AND coalesce(a.correlation_version, 0) < p.until
            UNION ALL
            SELECT r.event_sample_key, r.related_sample_key, 1 FROM public.correlation_rule r WHERE r.id = a.correlation_rule_id
        ) f
          JOIN public.component_event_rule own ON own.id = a.raised_by_rule_id AND own.sample_key = f.event_sample_key
          JOIN public.alarm c ON c.id = a.cause_alarm_id
          JOIN public.component_event_rule theirs ON theirs.id = c.raised_by_rule_id AND theirs.sample_key = f.related_sample_key
          ORDER BY f.place LIMIT 1)
      WHERE a.correlation_rule_id IS NOT NULL;

    -- Only where there are rows: an update of none still counts as a change to
    -- the rules, and a server reads a count of none as "not written yet".
    IF EXISTS (SELECT 1 FROM public.correlation_rule) THEN
    UPDATE public.correlation_rule SET
        events = jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
            'sample_key', nullif(event_sample_key, ''), 'event_type', nullif(event_event_type, ''),
            'same_port', CASE WHEN same_port AND side = 'downstream' THEN true END))),
        related_events = jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
            'sample_key', nullif(related_sample_key, ''), 'event_type', nullif(related_event_type, ''),
            'alarm_effect', nullif(related_alarm_effect, ''), 'caused', related_caused,
            'same_port', CASE WHEN same_port AND side <> 'downstream' THEN true END)));

    END IF;

    IF EXISTS (SELECT 1 FROM public.past_correlation_rule) THEN
    UPDATE public.past_correlation_rule SET
        events = jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
            'sample_key', event_sample_key,
            'same_port', CASE WHEN same_port AND side = 'downstream' THEN true END))),
        related_events = jsonb_build_array(jsonb_strip_nulls(jsonb_build_object(
            'sample_key', related_sample_key, 'alarm_effect', nullif(related_alarm_effect, ''), 'caused', related_caused,
            'same_port', CASE WHEN same_port AND side <> 'downstream' THEN true END)));
    END IF;
  END IF;
END
$$;

-- The audit history of a rule reads in the shape a rule has now.
CREATE OR REPLACE FUNCTION pg_temp.listed_rule(image jsonb) RETURNS jsonb LANGUAGE sql AS $f$
  SELECT CASE WHEN jsonb_typeof(image->'event') = 'object' AND jsonb_typeof(image->'related_event') = 'object' THEN
    image || jsonb_build_object(
      'event', jsonb_build_array((image->'event') || CASE WHEN image->'relationship'->>'side' = 'downstream' AND (image->'relationship'->>'same_port')::boolean
        THEN '{"same_port": true}'::jsonb ELSE '{}'::jsonb END),
      'related_event', jsonb_build_array((image->'related_event') || CASE WHEN image->'relationship'->>'side' IS DISTINCT FROM 'downstream' AND (image->'relationship'->>'same_port')::boolean
        THEN '{"same_port": true}'::jsonb ELSE '{}'::jsonb END),
      'relationship', (image->'relationship') - 'same_port')
    ELSE image END
$f$;
UPDATE public.audit_log SET old = pg_temp.listed_rule(old), new = pg_temp.listed_rule(new)
  WHERE resource = 'correlation_rule'
    AND (jsonb_typeof(old->'event') = 'object' OR jsonb_typeof(new->'event') = 'object');
DROP FUNCTION pg_temp.listed_rule(jsonb);

ALTER TABLE public.correlation_rule
    ALTER COLUMN events SET NOT NULL,
    ALTER COLUMN related_events SET NOT NULL,
    DROP COLUMN IF EXISTS event_sample_key,
    DROP COLUMN IF EXISTS event_event_type,
    DROP COLUMN IF EXISTS related_sample_key,
    DROP COLUMN IF EXISTS related_event_type,
    DROP COLUMN IF EXISTS related_alarm_effect,
    DROP COLUMN IF EXISTS related_caused,
    DROP COLUMN IF EXISTS same_port;
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_events_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_events_check CHECK (
    CASE WHEN jsonb_typeof(events) = 'array' AND jsonb_typeof(related_events) = 'array'
    THEN jsonb_array_length(events) > 0 AND jsonb_array_length(related_events) > 0 ELSE false END);

ALTER TABLE public.past_correlation_rule
    ALTER COLUMN events SET NOT NULL,
    ALTER COLUMN related_events SET NOT NULL,
    DROP COLUMN IF EXISTS event_sample_key,
    DROP COLUMN IF EXISTS related_sample_key,
    DROP COLUMN IF EXISTS related_alarm_effect,
    DROP COLUMN IF EXISTS related_caused,
    DROP COLUMN IF EXISTS same_port;

-- migrate:down

-- A rule goes back to the first entry of each list: the others are lost.
ALTER TABLE public.correlation_rule
    ADD COLUMN IF NOT EXISTS event_sample_key text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS event_event_type text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS related_sample_key text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS related_event_type text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS related_alarm_effect text NOT NULL DEFAULT ''
        CONSTRAINT correlation_rule_effect_check CHECK (related_alarm_effect IN ('', 'outage', 'degraded')),
    ADD COLUMN IF NOT EXISTS related_caused boolean,
    ADD COLUMN IF NOT EXISTS same_port boolean NOT NULL DEFAULT false;
ALTER TABLE public.past_correlation_rule
    ADD COLUMN IF NOT EXISTS event_sample_key text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS related_sample_key text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS related_alarm_effect text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS related_caused boolean,
    ADD COLUMN IF NOT EXISTS same_port boolean NOT NULL DEFAULT false;
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
      WHERE table_schema = 'public' AND table_name = 'correlation_rule' AND column_name = 'events') THEN
    UPDATE public.correlation_rule SET
        event_sample_key = coalesce(events->0->>'sample_key', ''), event_event_type = coalesce(events->0->>'event_type', ''),
        related_sample_key = coalesce(related_events->0->>'sample_key', ''), related_event_type = coalesce(related_events->0->>'event_type', ''),
        related_alarm_effect = coalesce(related_events->0->>'alarm_effect', ''), related_caused = (related_events->0->>'caused')::boolean,
        same_port = coalesce((events->0->>'same_port')::boolean, (related_events->0->>'same_port')::boolean, false);
    UPDATE public.past_correlation_rule SET
        event_sample_key = coalesce(events->0->>'sample_key', ''), related_sample_key = coalesce(related_events->0->>'sample_key', ''),
        related_alarm_effect = coalesce(related_events->0->>'alarm_effect', ''), related_caused = (related_events->0->>'caused')::boolean,
        same_port = coalesce((events->0->>'same_port')::boolean, (related_events->0->>'same_port')::boolean, false);
  END IF;
END
$$;
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_events_check;
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_event_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_event_check CHECK ((event_sample_key = '') <> (event_event_type = ''));
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_related_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_related_check CHECK ((related_sample_key = '') <> (related_event_type = ''));
ALTER TABLE public.correlation_rule DROP COLUMN IF EXISTS events, DROP COLUMN IF EXISTS related_events;
ALTER TABLE public.past_correlation_rule DROP COLUMN IF EXISTS events, DROP COLUMN IF EXISTS related_events;
ALTER TABLE public.alarm DROP COLUMN IF EXISTS cause_event_key, DROP COLUMN IF EXISTS cause_related_key;

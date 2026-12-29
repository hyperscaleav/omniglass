-- migrate:up

-- A correlation rule (#4174, ADR-4174): a related event, on a component the
-- event's component is connected to, caused the event. The three causes the
-- platform knows were a list in the code; the boot seed now writes them here,
-- and an operator can switch each off. The gateway refuses a field that nothing
-- reads yet, so no row holds one that means nothing.
CREATE TABLE IF NOT EXISTS public.correlation_rule (
    id uuid DEFAULT uuidv7() PRIMARY KEY,
    namespace text NOT NULL DEFAULT 'local' CONSTRAINT correlation_rule_namespace_check CHECK (namespace ~ '^[a-z0-9][a-z0-9-]*$'),
    name text NOT NULL,
    label text,
    description text NOT NULL DEFAULT '',
    event_sample_key text NOT NULL DEFAULT '',
    event_event_type text NOT NULL DEFAULT '',
    related_sample_key text NOT NULL DEFAULT '',
    related_event_type text NOT NULL DEFAULT '',
    related_alarm_effect text NOT NULL DEFAULT '' CONSTRAINT correlation_rule_effect_check CHECK (related_alarm_effect IN ('', 'outage', 'degraded')),
    related_caused boolean,
    side text NOT NULL CONSTRAINT correlation_rule_side_check CHECK (side IN ('upstream', 'downstream')),
    protocols text[] NOT NULL CONSTRAINT correlation_rule_protocols_check CHECK (cardinality(protocols) > 0),
    same_port boolean NOT NULL DEFAULT false,
    time_limit interval NOT NULL CONSTRAINT correlation_rule_time_limit_check CHECK (time_limit > interval '0'),
    cause boolean NOT NULL DEFAULT false,
    enabled boolean NOT NULL DEFAULT false,
    official boolean NOT NULL DEFAULT false,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT correlation_rule_namespace_name_key UNIQUE (namespace, name),
    CONSTRAINT correlation_rule_builtin_official_check CHECK (namespace <> 'builtin' OR official),
    CONSTRAINT correlation_rule_event_check CHECK ((event_sample_key = '') <> (event_event_type = '')),
    CONSTRAINT correlation_rule_related_check CHECK ((related_sample_key = '') <> (related_event_type = ''))
);

-- The search path (ADR-0318): local, then the builtin rows local does not shadow.
CREATE OR REPLACE FUNCTION public.correlation_rule_in_effect() RETURNS SETOF public.correlation_rule LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.correlation_rule t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.correlation_rule l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;

CREATE OR REPLACE TRIGGER correlation_rule_local_name_free BEFORE INSERT OR UPDATE OF name, namespace ON public.correlation_rule
  FOR EACH ROW EXECUTE FUNCTION public.catalog_local_name_free();

-- A server keeps the rules in memory. Every write to them adds one to this
-- number, in the same transaction, and each round reads it with the alarms: a
-- server that holds an older number reads the rules again.
CREATE TABLE IF NOT EXISTS public.correlation_rule_version (
    only_row boolean DEFAULT true PRIMARY KEY CONSTRAINT correlation_rule_version_one_row CHECK (only_row),
    version bigint NOT NULL
);

CREATE OR REPLACE FUNCTION public.correlation_rule_changed() RETURNS trigger LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.correlation_rule_version AS v (version) VALUES (1)
  ON CONFLICT (only_row) DO UPDATE SET version = v.version + 1;
  RETURN NULL;
END
$f$;

CREATE OR REPLACE TRIGGER correlation_rule_changed AFTER INSERT OR UPDATE OR DELETE ON public.correlation_rule
  FOR EACH STATEMENT EXECUTE FUNCTION public.correlation_rule_changed();

-- How an alarm was linked. cause_alarm_id is its direct cause, where
-- root_alarm_id is the root of the whole chain. The rule and the relationship
-- (what it carries, the component at its other end and the port there) are of the
-- alarm's own component. cause_component_id has no key: it is read with the
-- component when that is still there. All stay as history once the alarm clears.
ALTER TABLE public.alarm
    ADD COLUMN IF NOT EXISTS cause_alarm_id uuid REFERENCES public.alarm(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS correlation_rule_id uuid REFERENCES public.correlation_rule(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS cause_component_id uuid,
    ADD COLUMN IF NOT EXISTS cause_protocol text,
    ADD COLUMN IF NOT EXISTS cause_port text;
CREATE INDEX IF NOT EXISTS alarm_cause_idx ON public.alarm USING btree (cause_alarm_id) WHERE cause_alarm_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS alarm_correlation_rule_idx ON public.alarm USING btree (correlation_rule_id) WHERE correlation_rule_id IS NOT NULL;

-- When the event an alarm is about happened, where that is not when the alarm
-- was raised: a severity turned on opens an alarm for a rule that fired long
-- before. NULL is raised_at. A rule's time limit is between two events.
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS event_at timestamp with time zone;

-- migrate:down

ALTER TABLE public.alarm DROP COLUMN IF EXISTS event_at;
DROP INDEX IF EXISTS public.alarm_correlation_rule_idx;
DROP INDEX IF EXISTS public.alarm_cause_idx;
ALTER TABLE public.alarm
    DROP COLUMN IF EXISTS cause_port,
    DROP COLUMN IF EXISTS cause_protocol,
    DROP COLUMN IF EXISTS cause_component_id,
    DROP COLUMN IF EXISTS correlation_rule_id,
    DROP COLUMN IF EXISTS cause_alarm_id;
DROP FUNCTION IF EXISTS public.correlation_rule_in_effect();
DROP TABLE IF EXISTS public.correlation_rule;
DROP FUNCTION IF EXISTS public.correlation_rule_changed();
DROP TABLE IF EXISTS public.correlation_rule_version;

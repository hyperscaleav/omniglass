-- migrate:up

-- An operator's own correlation rules (#4197, ADR-4197).
--
-- "when" narrows what the rule's fields picked: an expression over the two
-- events and their relationship, '' for a rule that says no more.
--
-- since is the version of the rules (correlation_rule_version) from which this
-- rule, as it stands, applies: to the alarms that opened at that version or
-- later. 0 is every open alarm.
ALTER TABLE public.correlation_rule ADD COLUMN IF NOT EXISTS "when" text NOT NULL DEFAULT '';
ALTER TABLE public.correlation_rule ADD COLUMN IF NOT EXISTS since bigint NOT NULL DEFAULT 0;

-- type is what a rule says of its two events. It replaces the cause switch, which
-- every rule had on: nothing could save one with it off. caused_by is that same
-- meaning, and the only type so far.
ALTER TABLE public.correlation_rule ADD COLUMN IF NOT EXISTS type text NOT NULL DEFAULT 'caused_by'
    CONSTRAINT correlation_rule_type_check CHECK (type IN ('caused_by'));
ALTER TABLE public.correlation_rule DROP COLUMN IF EXISTS cause;

-- The rules as they were, for the alarms that opened under them: a change to a
-- rule that is on applies to new alarms, so the alarms already open go on being
-- asked by the rule they opened under. A row is written when such a rule is
-- changed, switched off or deleted, and removed once no open alarm needs it. It
-- applies to the alarms that opened from version since up to, not including,
-- version until. rule_id has no foreign key: the rule may be gone.
--
-- included is a form that applies to no alarm any more: the change took in the open
-- ones. It is kept for some minutes so that the sweep can ask again an alarm that a
-- round put under a root by it at that very moment.
CREATE TABLE IF NOT EXISTS public.correlation_rule_past (
    id uuid DEFAULT uuidv7() PRIMARY KEY,
    rule_id uuid NOT NULL,
    rule_name text NOT NULL,
    event_sample_key text NOT NULL,
    related_sample_key text NOT NULL,
    related_alarm_effect text NOT NULL,
    related_caused boolean,
    side text NOT NULL,
    protocols text[] NOT NULL,
    same_port boolean NOT NULL,
    time_limit interval NOT NULL,
    "when" text NOT NULL,
    rule_official boolean NOT NULL,
    since bigint NOT NULL,
    until bigint NOT NULL,
    included boolean NOT NULL DEFAULT false,
    replaced_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT correlation_rule_past_range_check CHECK (since < until)
);
CREATE INDEX IF NOT EXISTS correlation_rule_past_rule_idx ON public.correlation_rule_past (rule_id);

-- Servers keep these in memory with the rules, so a change to them counts the
-- same way.
CREATE OR REPLACE TRIGGER correlation_rule_past_changed AFTER INSERT OR UPDATE OR DELETE ON public.correlation_rule_past
  FOR EACH STATEMENT EXECUTE FUNCTION public.correlation_rule_changed();

-- correlation_version is the version of the rules an alarm opened at, NULL for
-- one from before there were any. correlation_facts is what its component said
-- of itself then, for a rule's "when" to read: the values a rule that was on
-- could read, and no others. It is NULL when no rule read any. correlation_own is
-- whether an operator's rule was needed to put the alarm under its root, at any step
-- on the way: what the limit on a group counts.
ALTER TABLE public.alarm
    ADD COLUMN IF NOT EXISTS correlation_version bigint,
    ADD COLUMN IF NOT EXISTS correlation_facts jsonb,
    ADD COLUMN IF NOT EXISTS correlation_own boolean NOT NULL DEFAULT false;

-- migrate:down

ALTER TABLE public.alarm
    DROP COLUMN IF EXISTS correlation_own,
    DROP COLUMN IF EXISTS correlation_facts,
    DROP COLUMN IF EXISTS correlation_version;
DROP TABLE IF EXISTS public.correlation_rule_past;
ALTER TABLE public.correlation_rule ADD COLUMN IF NOT EXISTS cause boolean NOT NULL DEFAULT true;
ALTER TABLE public.correlation_rule ALTER COLUMN cause SET DEFAULT false;
ALTER TABLE public.correlation_rule DROP COLUMN IF EXISTS type;
ALTER TABLE public.correlation_rule DROP COLUMN IF EXISTS since;
ALTER TABLE public.correlation_rule DROP COLUMN IF EXISTS "when";

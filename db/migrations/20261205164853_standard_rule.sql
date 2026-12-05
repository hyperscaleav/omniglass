-- migrate:up

-- #3205 (epic #3200, ADR-3200): a standard declares rules over its slots. A
-- standard rule is event-rule-shaped (fire criteria, an optional clear
-- criteria, sustains, a severity level) but its environment is the
-- standard's slots, its owner the standard and its alarm the system's, so it
-- is its own table rather than an owner kind on event_rule (the architect's
-- default of 2026-12-05). It lives on the standard row until standard
-- revisions (#2977) and variants (#3180) land (#3212).
CREATE TABLE IF NOT EXISTS public.standard_rule (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    standard_id uuid NOT NULL REFERENCES public.standard(id) ON DELETE CASCADE,
    name text NOT NULL,
    label text,
    description text NOT NULL DEFAULT '',
    fire_criteria text NOT NULL,
    clear_criteria text,
    fire_sustain_seconds integer NOT NULL DEFAULT 0 CHECK (fire_sustain_seconds >= 0),
    clear_sustain_seconds integer NOT NULL DEFAULT 0 CHECK (clear_sustain_seconds >= 0),
    severity text NOT NULL REFERENCES public.severity_level(name) ON UPDATE CASCADE,
    message text NOT NULL DEFAULT '',
    enabled boolean NOT NULL DEFAULT true,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT standard_rule_name_key UNIQUE (standard_id, name)
);

-- The keys each rule reads on each slot, derived from its criteria at save:
-- the dispatch index a member's sample is looked up in (#3207), so a sample of
-- a key no standard rule reads, or on a component in no conforming system,
-- does no standard-rule work.
CREATE TABLE IF NOT EXISTS public.standard_rule_read (
    rule_id uuid NOT NULL REFERENCES public.standard_rule(id) ON DELETE CASCADE,
    standard_id uuid NOT NULL REFERENCES public.standard(id) ON DELETE CASCADE,
    slot_name text NOT NULL,
    key text NOT NULL,
    PRIMARY KEY (rule_id, slot_name, key)
);

CREATE INDEX IF NOT EXISTS standard_rule_read_dispatch_idx ON public.standard_rule_read (standard_id, slot_name, key);
CREATE INDEX IF NOT EXISTS standard_rule_read_key_idx ON public.standard_rule_read (key);

-- A system alarm names the standard rule that raised it.
ALTER TABLE public.alarm ADD COLUMN IF NOT EXISTS standard_rule_id uuid REFERENCES public.standard_rule(id) ON DELETE SET NULL;

-- migrate:down

ALTER TABLE public.alarm DROP COLUMN IF EXISTS standard_rule_id;
DROP TABLE IF EXISTS public.standard_rule_read;
DROP TABLE IF EXISTS public.standard_rule;

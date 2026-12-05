-- migrate:up

-- A calc rule's input may fold its key over a standard window (#3168, epic
-- #3103): window is the window's canonical expression (month, last_7d,
-- previous(week)), window_zone its IANA zone (null for a rolling window), and
-- fold the fold's canonical expression (time_in_state("healthy")). The input
-- then binds one number. A window and a fold go together, and a folded input
-- is not also a window_seconds read; the gateway refuses the rest on its
-- field first.
ALTER TABLE public.calc_rule_input ADD COLUMN IF NOT EXISTS "window" text;
ALTER TABLE public.calc_rule_input ADD COLUMN IF NOT EXISTS window_zone text;
ALTER TABLE public.calc_rule_input ADD COLUMN IF NOT EXISTS fold text;
ALTER TABLE public.calc_rule_input DROP CONSTRAINT IF EXISTS calc_rule_input_fold_check;
ALTER TABLE public.calc_rule_input ADD CONSTRAINT calc_rule_input_fold_check
    CHECK (("window" IS NULL) = (fold IS NULL)
        AND ("window" IS NULL OR window_seconds IS NULL)
        AND (window_zone IS NULL OR "window" IS NOT NULL));

-- A rule reads a key once per instance, and once per fold and window: one
-- key folded two ways, or over two windows, is two inputs.
DROP INDEX IF EXISTS public.calc_rule_input_property_key;
DROP INDEX IF EXISTS public.calc_rule_input_metric_key;
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_property_key ON public.calc_rule_input
    (property_type_id, rule_id, instance, coalesce(fold, ''), coalesce("window", ''), coalesce(window_zone, ''))
    WHERE property_type_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_metric_key ON public.calc_rule_input
    (metric_type_id, rule_id, instance, coalesce(fold, ''), coalesce("window", ''), coalesce(window_zone, ''))
    WHERE metric_type_id IS NOT NULL;

-- The span a windowed fold last read on an owner: window_start and
-- window_end are the window's resolved span, covered_from and
-- covered_through the part of it recorded data covers (an owner created
-- mid-window covers less; a read ends at now). Null when the rule reads no
-- fold, or its fold found no value.
ALTER TABLE public.calc_rule_state ADD COLUMN IF NOT EXISTS window_start timestamp with time zone;
ALTER TABLE public.calc_rule_state ADD COLUMN IF NOT EXISTS window_end timestamp with time zone;
ALTER TABLE public.calc_rule_state ADD COLUMN IF NOT EXISTS covered_from timestamp with time zone;
ALTER TABLE public.calc_rule_state ADD COLUMN IF NOT EXISTS covered_through timestamp with time zone;

-- migrate:down

ALTER TABLE public.calc_rule_state DROP COLUMN IF EXISTS covered_through;
ALTER TABLE public.calc_rule_state DROP COLUMN IF EXISTS covered_from;
ALTER TABLE public.calc_rule_state DROP COLUMN IF EXISTS window_end;
ALTER TABLE public.calc_rule_state DROP COLUMN IF EXISTS window_start;
DROP INDEX IF EXISTS public.calc_rule_input_property_key;
DROP INDEX IF EXISTS public.calc_rule_input_metric_key;
-- Below this a rule reads a key once per instance: a folded input past the
-- first on its key and instance cannot be held there, and goes, as every
-- folded input does (its rule's reduce then names an alias nothing binds,
-- which the rule's calc_error says).
DELETE FROM public.calc_rule_input WHERE fold IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_property_key ON public.calc_rule_input (property_type_id, rule_id, instance)
    WHERE property_type_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_metric_key ON public.calc_rule_input (metric_type_id, rule_id, instance)
    WHERE metric_type_id IS NOT NULL;
ALTER TABLE public.calc_rule_input DROP CONSTRAINT IF EXISTS calc_rule_input_fold_check;
ALTER TABLE public.calc_rule_input DROP COLUMN IF EXISTS fold;
ALTER TABLE public.calc_rule_input DROP COLUMN IF EXISTS window_zone;
ALTER TABLE public.calc_rule_input DROP COLUMN IF EXISTS "window";

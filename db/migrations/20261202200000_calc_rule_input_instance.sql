-- migrate:up

-- A calc rule's input may name an instance of its key (#2905, ADR-2877): the
-- input then reads that one value of the key on an owner (outlet 3 of a PDU's
-- outlet-state is instance 3), and the empty instance, the default, reads
-- every instance as an input always has. A key is read once per instance per
-- rule, so one rule may read outlet-state at 1 and at 3.
ALTER TABLE public.calc_rule_input ADD COLUMN IF NOT EXISTS instance text NOT NULL DEFAULT '';

DROP INDEX IF EXISTS public.calc_rule_input_property_key;
DROP INDEX IF EXISTS public.calc_rule_input_metric_key;
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_property_key ON public.calc_rule_input (property_type_id, rule_id, instance)
    WHERE property_type_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_metric_key ON public.calc_rule_input (metric_type_id, rule_id, instance)
    WHERE metric_type_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.calc_rule_input_property_key;
DROP INDEX IF EXISTS public.calc_rule_input_metric_key;
-- Below this a rule reads a key once: an input past the first on its key in
-- a rule cannot be held there, and goes (its rule's reduce then names an
-- alias nothing binds, which the rule's calc_error says).
DELETE FROM public.calc_rule_input i USING public.calc_rule_input f
WHERE f.rule_id = i.rule_id AND f.position < i.position
  AND (f.property_type_id = i.property_type_id OR f.metric_type_id = i.metric_type_id);
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_property_key ON public.calc_rule_input (property_type_id, rule_id)
    WHERE property_type_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS calc_rule_input_metric_key ON public.calc_rule_input (metric_type_id, rule_id)
    WHERE metric_type_id IS NOT NULL;
ALTER TABLE public.calc_rule_input DROP COLUMN IF EXISTS instance;

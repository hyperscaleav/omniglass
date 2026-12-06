-- migrate:up

-- One-time data backfill: a calc reduce reads the owner's cascaded variables
-- as var (#3256), so the calc site reserves it (rules.CalcReservedNames) and
-- an alias may no longer take it. A rule of either tier holding such an alias
-- is disabled, as 20261127011751_calc_rule_alias_reserved_expr118 disabled
-- the names reserved then, and reads back with a calc_error on that alias
-- until it is renamed. Idempotent.
UPDATE public.component_calc_rule c SET enabled = false
WHERE c.enabled AND EXISTS (
    SELECT 1 FROM public.component_calc_rule_input i
    WHERE i.rule_id = c.id AND i.alias = ANY (ARRAY['var']::text[]));

UPDATE public.system_calc_rule c SET enabled = false
WHERE c.enabled AND EXISTS (
    SELECT 1 FROM public.system_calc_rule_input i
    WHERE i.rule_id = c.id AND i.alias = ANY (ARRAY['var']::text[]));

-- migrate:down

-- A data backfill is not reversed: re-enabling a rule is an operator's act.
SELECT 1;

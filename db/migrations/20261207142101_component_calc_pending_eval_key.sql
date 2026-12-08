-- migrate:up

-- A component calc mark carries its evaluation key (#3322, #3218 decision 26), so a
-- replica's claim of the marks of the keys it holds is a search of an index,
-- not a walk past a peer's marks computing each one's key by joins. The key is
-- the component's primary system's, else its location's, else the fleet's, as
-- the application's evalKeySQL says; the application writes it with every mark
-- and re-keys it, in the move's transaction, when a component's key moves. A
-- mark is derived state: the backfill keys the marks already pending and keeps
-- every one.
ALTER TABLE public.component_calc_rule_pending ADD COLUMN IF NOT EXISTS eval_key text;
UPDATE public.component_calc_rule_pending p SET eval_key = coalesce(
    (SELECT 'system:' || m.system_id::text FROM public.system_member m WHERE m.component_id = p.component_id AND m.is_primary),
    (SELECT 'location:' || c.location_id::text FROM public.component c WHERE c.id = p.component_id AND c.location_id IS NOT NULL),
    'fleet')
WHERE p.eval_key IS NULL;
ALTER TABLE public.component_calc_rule_pending ALTER COLUMN eval_key SET NOT NULL;
CREATE INDEX IF NOT EXISTS component_calc_rule_pending_eval_key_idx ON public.component_calc_rule_pending (eval_key, marked_at);

-- migrate:down

DROP INDEX IF EXISTS public.component_calc_rule_pending_eval_key_idx;
ALTER TABLE public.component_calc_rule_pending DROP COLUMN IF EXISTS eval_key;

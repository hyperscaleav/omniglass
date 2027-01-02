-- migrate:up

-- The shipped rule an operator's rule was copied from (#3759, ADR-3759), so that
-- switching the copy on can switch the original off in the same write. Nothing
-- reads it while alarms are evaluated. A shipped rule an upgrade removes leaves
-- its copies as rules of their own.
ALTER TABLE public.correlation_rule
    ADD COLUMN IF NOT EXISTS copied_from uuid REFERENCES public.correlation_rule(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS correlation_rule_copied_from_idx ON public.correlation_rule USING btree (copied_from) WHERE copied_from IS NOT NULL;

-- migrate:down
DROP INDEX IF EXISTS public.correlation_rule_copied_from_idx;
ALTER TABLE public.correlation_rule DROP COLUMN IF EXISTS copied_from;

-- migrate:up

-- #3102 (epic #2895, ADR-2895): health is severity plus a structured cause.
-- Each recorded health transition (a property sample the rollup writes,
-- source_rule 'health-rollup') gains cause, 'impacted' when every alarm
-- pulling its owner down is a consequence of an upstream outage, 'own'
-- otherwise, and root_alarm_id, the earliest root alarm it sits under (its
-- component read through it), set on an impacted row and on a mixed one. Both
-- stay NULL on every other sample and on a healthy row. Nullable with no
-- default, so the add rewrites nothing; the CHECK is added NOT VALID, so it
-- holds every new row without scanning the series.
ALTER TABLE public.property
    ADD COLUMN IF NOT EXISTS cause text,
    ADD COLUMN IF NOT EXISTS root_alarm_id uuid REFERENCES public.alarm(id) ON DELETE SET NULL;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'property_cause_check') THEN
        ALTER TABLE public.property ADD CONSTRAINT property_cause_check CHECK (
            (cause IS NULL OR (cause = ANY (ARRAY['own'::text, 'impacted'::text]) AND source_rule = 'health-rollup'))
            AND (root_alarm_id IS NULL OR cause IS NOT NULL)) NOT VALID;
    END IF;
END $$;

-- A root alarm deleted with its component sets its references NULL; the
-- partial index keeps that from scanning the series. #2607 groups minutes
-- lost by root through it too.
CREATE INDEX IF NOT EXISTS property_root_alarm_idx ON public.property (root_alarm_id) WHERE root_alarm_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.property_root_alarm_idx;
ALTER TABLE public.property DROP CONSTRAINT IF EXISTS property_cause_check;
ALTER TABLE public.property DROP COLUMN IF EXISTS root_alarm_id;
ALTER TABLE public.property DROP COLUMN IF EXISTS cause;

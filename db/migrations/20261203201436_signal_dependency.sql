-- migrate:up

-- #3099 (epic #2895, ADR-2895): a signal dependency says the dependent's
-- function depends on the upstream (a decoder on a video server, a speaker on
-- an amplifier, a touch panel on a control processor). It holds nothing, so
-- no hold set or upstream gate follows it; it exists so the upstream's outage
-- explains the dependent's alarms. Its role (media, audio or control) words
-- the explanation and is required on this kind, refused on every other.
ALTER TABLE public.component_dependency
    ADD COLUMN IF NOT EXISTS signal text;

ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_kind_check;
ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_kind_check
    CHECK (kind = ANY (ARRAY['power'::text, 'host'::text, 'path'::text, 'signal'::text]));

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'component_dependency_signal_check') THEN
        ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_signal_check CHECK (
            (kind = 'signal'::text) = (signal IS NOT NULL)
            AND (signal IS NULL OR signal = ANY (ARRAY['media'::text, 'audio'::text, 'control'::text])));
    END IF;
END $$;

-- migrate:down

ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_signal_check;
DELETE FROM public.component_dependency WHERE kind = 'signal';
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_kind_check;
ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_kind_check
    CHECK (kind = ANY (ARRAY['power'::text, 'host'::text, 'path'::text]));
ALTER TABLE public.component_dependency DROP COLUMN IF EXISTS signal;

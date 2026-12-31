-- migrate:up

-- A command sent through another component keeps that component's name once it
-- is deleted (#3753). via_component_id is cleared with the component, so the
-- history of the component the command was for would otherwise lose who sent it.
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS via_name text;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS via_label text;

-- Stamped as the component is deleted, so no backfill writes the whole
-- history. It clears via_component_id in the same write, which leaves the
-- foreign key's SET NULL no rows to write a second time.
CREATE OR REPLACE FUNCTION public.command_keep_via_name() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    UPDATE public.command SET via_name = OLD.name, via_label = OLD.label, via_component_id = NULL
        WHERE via_component_id = OLD.id;
    RETURN OLD;
END $$;
DROP TRIGGER IF EXISTS command_keep_via_name ON public.component;
CREATE TRIGGER command_keep_via_name BEFORE DELETE ON public.component
    FOR EACH ROW EXECUTE FUNCTION public.command_keep_via_name();


-- check is a command the server did not send: what feeds the component it
-- would power cycle had changed since it was issued.
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_settled_by_check;
ALTER TABLE public.command ADD CONSTRAINT command_settled_by_check
    CHECK (settled_by IS NULL OR settled_by = ANY (ARRAY['issue'::text, 'reply'::text, 'observation'::text, 'window'::text, 'check'::text])) NOT VALID;

-- migrate:down

DROP TRIGGER IF EXISTS command_keep_via_name ON public.component;
DROP FUNCTION IF EXISTS public.command_keep_via_name();

UPDATE public.command SET settled_by = 'reply' WHERE settled_by = 'check';
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_settled_by_check;
ALTER TABLE public.command ADD CONSTRAINT command_settled_by_check
    CHECK (settled_by IS NULL OR settled_by = ANY (ARRAY['issue'::text, 'reply'::text, 'observation'::text, 'window'::text]));
ALTER TABLE public.command DROP COLUMN IF EXISTS via_label;
ALTER TABLE public.command DROP COLUMN IF EXISTS via_name;

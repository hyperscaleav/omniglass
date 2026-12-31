-- migrate:up

-- A command sent through another component keeps that component's name once it
-- is deleted (#3753). via_component_id is cleared with the component, so the
-- history of the component the command was for would otherwise lose who sent it.
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS via_name text;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS via_label text;
UPDATE public.command c SET via_name = v.name, via_label = v.label
    FROM public.component v WHERE v.id = c.via_component_id AND c.via_name IS NULL;

-- check is a command the server did not send: what feeds the component it
-- would power cycle had changed since it was issued.
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_settled_by_check;
ALTER TABLE public.command ADD CONSTRAINT command_settled_by_check
    CHECK (settled_by IS NULL OR settled_by = ANY (ARRAY['issue'::text, 'reply'::text, 'observation'::text, 'window'::text, 'check'::text])) NOT VALID;

-- migrate:down

UPDATE public.command SET settled_by = 'reply' WHERE settled_by = 'check';
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_settled_by_check;
ALTER TABLE public.command ADD CONSTRAINT command_settled_by_check
    CHECK (settled_by IS NULL OR settled_by = ANY (ARRAY['issue'::text, 'reply'::text, 'observation'::text, 'window'::text]));
ALTER TABLE public.command DROP COLUMN IF EXISTS via_label;
ALTER TABLE public.command DROP COLUMN IF EXISTS via_name;

-- migrate:up

-- #3752: component_dependency holds host links alone from here on. The
-- migration before this one moved every other kind into connections, so the
-- columns only those used go, and a server from before the move cannot write
-- one here unseen.
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_signal_check;
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_port_check;
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_outlet_check;
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_kind_check;
ALTER TABLE public.component_dependency DROP COLUMN IF EXISTS signal;
ALTER TABLE public.component_dependency DROP COLUMN IF EXISTS port;
ALTER TABLE public.component_dependency DROP COLUMN IF EXISTS outlet;
ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_kind_check CHECK (kind = 'host'::text);

-- migrate:down

ALTER TABLE public.component_dependency ADD COLUMN IF NOT EXISTS outlet text;
ALTER TABLE public.component_dependency ADD COLUMN IF NOT EXISTS port text;
ALTER TABLE public.component_dependency ADD COLUMN IF NOT EXISTS signal text;
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_kind_check;
ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_kind_check
    CHECK (kind = ANY (ARRAY['power'::text, 'host'::text, 'path'::text, 'signal'::text]));
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_outlet_check;
ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_outlet_check CHECK (
    ((kind = 'power'::text) AND (outlet IS NOT NULL) AND (char_length(outlet) BETWEEN 1 AND 64))
    OR ((kind <> 'power'::text) AND (outlet IS NULL)));
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_port_check;
ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_port_check CHECK (
    port IS NULL OR ((kind = 'path'::text) AND (char_length(port) BETWEEN 1 AND 64)));
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_signal_check;
ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_signal_check CHECK (
    (kind = 'signal'::text) = (signal IS NOT NULL)
    AND (signal IS NULL OR signal = ANY (ARRAY['media'::text, 'audio'::text, 'control'::text])));

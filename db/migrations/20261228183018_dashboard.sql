-- migrate:up

-- A dashboard (#1829, ADR-1829): a named set of widgets on a grid, kept as a
-- versioned document. It is a catalog row like any other, keyed by namespace
-- and name. schema_version says which version of the document format variables
-- and widgets are written in. revision goes up with every write, so a save made
-- from an old copy can be refused. A widget keeps the query it reads by and never
-- the data, so a row here holds nothing a reader's scope would hide.
CREATE TABLE IF NOT EXISTS public.dashboard (
    id uuid DEFAULT uuidv7() PRIMARY KEY,
    namespace text NOT NULL DEFAULT 'local' CONSTRAINT dashboard_namespace_check CHECK (namespace ~ '^[a-z0-9][a-z0-9-]*$'),
    name text NOT NULL,
    label text,
    description text NOT NULL DEFAULT '',
    schema_version integer NOT NULL CONSTRAINT dashboard_schema_version_check CHECK (schema_version > 0),
    template_ref jsonb CONSTRAINT dashboard_template_ref_check CHECK (jsonb_typeof(template_ref) = 'object'),
    variables jsonb NOT NULL DEFAULT '[]'::jsonb CONSTRAINT dashboard_variables_check CHECK (jsonb_typeof(variables) = 'array'),
    widgets jsonb NOT NULL DEFAULT '[]'::jsonb CONSTRAINT dashboard_widgets_check CHECK (jsonb_typeof(widgets) = 'array'),
    revision integer NOT NULL DEFAULT 1 CONSTRAINT dashboard_revision_check CHECK (revision > 0),
    official boolean NOT NULL DEFAULT false,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT dashboard_namespace_name_key UNIQUE (namespace, name),
    CONSTRAINT dashboard_builtin_official_check CHECK (namespace <> 'builtin' OR official)
);

-- The search path (ADR-0318): local, then the builtin rows local does not shadow.
CREATE OR REPLACE FUNCTION public.dashboard_in_effect() RETURNS SETOF public.dashboard LANGUAGE sql STABLE AS $b$
  SELECT t.* FROM public.dashboard t
  WHERE t.namespace = 'local'
     OR (t.namespace = 'builtin' AND NOT EXISTS (
          SELECT 1 FROM public.dashboard l WHERE l.namespace = 'local' AND l.name = t.name))
$b$;

CREATE OR REPLACE TRIGGER dashboard_local_name_free BEFORE INSERT OR UPDATE OF name, namespace ON public.dashboard
  FOR EACH ROW EXECUTE FUNCTION public.catalog_local_name_free();

-- migrate:down

DROP FUNCTION IF EXISTS public.dashboard_in_effect();
DROP TABLE IF EXISTS public.dashboard;

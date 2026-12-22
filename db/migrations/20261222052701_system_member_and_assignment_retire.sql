-- migrate:up

-- #3636: system_member and system_slot_assignment are retired. Every row
-- moved into membership_relationship and slot_fill in the migration before
-- this one, which a test runs twice to show its backfill changes nothing the
-- second time.
DROP TABLE IF EXISTS public.system_slot_assignment;
DROP TABLE IF EXISTS public.system_member;
-- Its matching trigger went with the table; the function goes too.
DROP FUNCTION IF EXISTS public.match_due_member();

-- migrate:down

CREATE OR REPLACE FUNCTION public.match_due_member() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF TG_OP <> 'INSERT' THEN
    INSERT INTO public.match_due (component_id, system_id) VALUES (OLD.component_id, NULL), (NULL, OLD.system_id);
  END IF;
  IF TG_OP <> 'DELETE' THEN
    INSERT INTO public.match_due (component_id, system_id) VALUES (NEW.component_id, NULL), (NULL, NEW.system_id);
  END IF;
  RETURN NULL;
END
$f$;

CREATE TABLE IF NOT EXISTS public.system_member (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    is_primary boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    CONSTRAINT system_member_system_id_component_id_key UNIQUE (system_id, component_id)
);
CREATE INDEX IF NOT EXISTS system_member_component_idx ON public.system_member (component_id);
CREATE UNIQUE INDEX IF NOT EXISTS system_member_one_primary_idx ON public.system_member (component_id) WHERE is_primary;
CREATE INDEX IF NOT EXISTS system_member_system_idx ON public.system_member (system_id);
INSERT INTO public.system_member (id, is_primary, created_at, updated_at, component_id, system_id)
SELECT m.id, m.is_primary, m.created_at, m.created_at, m.upstream_component_id, m.downstream_system_id
FROM public.membership_relationship m WHERE m.upstream_component_id IS NOT NULL
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS public.system_slot_assignment (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    slot_id uuid NOT NULL REFERENCES public.system_slot(id) ON DELETE CASCADE,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    component_id uuid REFERENCES public.component(id) ON DELETE RESTRICT,
    system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    "position" integer NOT NULL,
    route_instance text,
    child_system_id uuid REFERENCES public.system(id) ON DELETE RESTRICT,
    CONSTRAINT system_slot_assignment_position_check CHECK ("position" >= 1),
    CONSTRAINT system_slot_assignment_member_check CHECK (num_nonnulls(component_id, child_system_id) = 1),
    CONSTRAINT system_slot_assignment_position_key UNIQUE (system_id, slot_id, "position") DEFERRABLE INITIALLY IMMEDIATE
);
CREATE UNIQUE INDEX IF NOT EXISTS system_slot_assignment_component_key ON public.system_slot_assignment (system_id, component_id);
CREATE UNIQUE INDEX IF NOT EXISTS system_slot_assignment_system_id_slot_id_component_id_key ON public.system_slot_assignment (system_id, slot_id, component_id);
CREATE UNIQUE INDEX IF NOT EXISTS system_slot_assignment_child_key ON public.system_slot_assignment (system_id, child_system_id) WHERE child_system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS system_slot_assignment_child_idx ON public.system_slot_assignment (child_system_id) WHERE child_system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS system_slot_assignment_component_idx ON public.system_slot_assignment (component_id);
CREATE INDEX IF NOT EXISTS system_slot_assignment_system_idx ON public.system_slot_assignment (system_id);
INSERT INTO public.system_slot_assignment (id, slot_id, created_at, component_id, system_id, "position", route_instance, child_system_id)
SELECT f.id, f.slot_id, f.created_at, m.upstream_component_id, f.system_id, f."position", f.route_instance, m.upstream_system_id
FROM public.slot_fill f JOIN public.membership_relationship m ON m.id = f.membership_relationship_id
WHERE NOT EXISTS (SELECT 1 FROM public.system_slot_assignment a WHERE a.id = f.id);


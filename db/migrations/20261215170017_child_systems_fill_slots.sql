-- migrate:up

-- #3657 (feature #3645): a child system can fill a slot on its parent.

-- A slot holds components or systems. A slot that holds systems can name the
-- standards a child must be built to; naming none accepts any child.
ALTER TABLE public.system_slot ADD COLUMN IF NOT EXISTS holds text NOT NULL DEFAULT 'components';
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_slot_holds_check') THEN
    ALTER TABLE public.system_slot ADD CONSTRAINT system_slot_holds_check
      CHECK (holds IN ('components', 'systems'));
  END IF;
END $$;

CREATE TABLE IF NOT EXISTS public.system_slot_standard (
    slot_id uuid NOT NULL REFERENCES public.system_slot(id) ON DELETE CASCADE,
    standard_id uuid NOT NULL REFERENCES public.standard(id) ON DELETE RESTRICT,
    PRIMARY KEY (slot_id, standard_id)
);

-- An assignment names a component or a child system, never both.
ALTER TABLE public.system_slot_assignment ALTER COLUMN component_id DROP NOT NULL;
ALTER TABLE public.system_slot_assignment ADD COLUMN IF NOT EXISTS child_system_id uuid
    REFERENCES public.system(id) ON DELETE RESTRICT;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_slot_assignment_member_check') THEN
    ALTER TABLE public.system_slot_assignment ADD CONSTRAINT system_slot_assignment_member_check
      CHECK (num_nonnulls(component_id, child_system_id) = 1);
  END IF;
END $$;
-- A child fills at most one slot on its parent.
CREATE UNIQUE INDEX IF NOT EXISTS system_slot_assignment_child_key
    ON public.system_slot_assignment (system_id, child_system_id) WHERE child_system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS system_slot_assignment_child_idx
    ON public.system_slot_assignment (child_system_id) WHERE child_system_id IS NOT NULL;

-- An alarm's slot row names at most one member: a component or a child
-- system. A deleted child leaves the slot named, as a deleted component does.
ALTER TABLE public.alarm_slot ADD COLUMN IF NOT EXISTS child_system_id uuid
    REFERENCES public.system(id) ON DELETE SET NULL;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'alarm_slot_member_check') THEN
    ALTER TABLE public.alarm_slot ADD CONSTRAINT alarm_slot_member_check
      CHECK (num_nonnulls(component_id, child_system_id) <= 1);
  END IF;
END $$;

-- migrate:down

ALTER TABLE public.alarm_slot DROP CONSTRAINT IF EXISTS alarm_slot_member_check;
ALTER TABLE public.alarm_slot DROP COLUMN IF EXISTS child_system_id;
DROP INDEX IF EXISTS public.system_slot_assignment_child_idx;
DROP INDEX IF EXISTS public.system_slot_assignment_child_key;
DELETE FROM public.system_slot_assignment WHERE child_system_id IS NOT NULL;
ALTER TABLE public.system_slot_assignment DROP CONSTRAINT IF EXISTS system_slot_assignment_member_check;
ALTER TABLE public.system_slot_assignment DROP COLUMN IF EXISTS child_system_id;
ALTER TABLE public.system_slot_assignment ALTER COLUMN component_id SET NOT NULL;
DROP TABLE IF EXISTS public.system_slot_standard;
ALTER TABLE public.system_slot DROP CONSTRAINT IF EXISTS system_slot_holds_check;
ALTER TABLE public.system_slot DROP COLUMN IF EXISTS holds;

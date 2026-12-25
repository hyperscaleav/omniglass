-- migrate:up

-- A service fills a system's slot through the link that ties its record to the
-- system (#3756), and never joins the system. So a fill hangs on one of two
-- relationships: a membership, as before, or a manages relationship. Exactly
-- one is set, and either names the fill's own system.
--
-- The index the new foreign key reads, as membership_relationship_fill_key is
-- for a membership.
CREATE UNIQUE INDEX IF NOT EXISTS manages_relationship_fill_key
    ON public.manages_relationship (id, downstream_system_id);

ALTER TABLE public.slot_fill ADD COLUMN IF NOT EXISTS manages_relationship_id uuid;
ALTER TABLE public.slot_fill ALTER COLUMN membership_relationship_id DROP NOT NULL;

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'slot_fill_manages_fkey') THEN
    ALTER TABLE public.slot_fill ADD CONSTRAINT slot_fill_manages_fkey FOREIGN KEY (manages_relationship_id, system_id)
        REFERENCES public.manages_relationship (id, downstream_system_id);
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'slot_fill_relationship_check') THEN
    ALTER TABLE public.slot_fill ADD CONSTRAINT slot_fill_relationship_check
        CHECK (num_nonnulls(membership_relationship_id, manages_relationship_id) = 1);
  END IF;
END $$;

-- A link fills one slot.
CREATE UNIQUE INDEX IF NOT EXISTS slot_fill_manages_key
    ON public.slot_fill (manages_relationship_id) WHERE manages_relationship_id IS NOT NULL;

-- migrate:down

-- The older server knows a fill on a membership only.
DELETE FROM public.slot_fill WHERE manages_relationship_id IS NOT NULL;
DROP INDEX IF EXISTS public.slot_fill_manages_key;
ALTER TABLE public.slot_fill DROP CONSTRAINT IF EXISTS slot_fill_relationship_check;
ALTER TABLE public.slot_fill DROP CONSTRAINT IF EXISTS slot_fill_manages_fkey;
ALTER TABLE public.slot_fill DROP COLUMN IF EXISTS manages_relationship_id;
ALTER TABLE public.slot_fill ALTER COLUMN membership_relationship_id SET NOT NULL;
DROP INDEX IF EXISTS public.manages_relationship_fill_key;

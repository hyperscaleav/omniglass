-- migrate:up

-- A system's due mark is a row per write, not one row per system (#3650).
-- A write that found a mark already there wrote nothing, so an evaluation that
-- spent that mark before the write committed could not see the write's value,
-- and nothing was left to evaluate it again. Now every write adds its own row,
-- and an evaluation deletes only the rows it can see, so a mark from a write
-- not yet committed outlives the evaluation. Neither waits on the other.
-- The marks are derived state: the rows already here are kept as they are.
ALTER TABLE public.system_event_rule_due ADD COLUMN IF NOT EXISTS mark_id bigint GENERATED ALWAYS AS IDENTITY;

DO $$
DECLARE pk text;
BEGIN
  SELECT con.conname INTO pk FROM pg_constraint con
   WHERE con.conrelid = 'public.system_event_rule_due'::regclass AND con.contype = 'p'
     AND array_length(con.conkey, 1) = 1;
  IF pk IS NOT NULL THEN
    EXECUTE format('ALTER TABLE public.system_event_rule_due DROP CONSTRAINT %I', pk);
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint
                  WHERE conrelid = 'public.system_event_rule_due'::regclass AND contype = 'p') THEN
    ALTER TABLE public.system_event_rule_due ADD CONSTRAINT system_event_rule_due_pkey PRIMARY KEY (system_id, mark_id);
  END IF;
END $$;

-- Whether the mark was made by a write that took something away or changed what
-- a rule asks (a component left its slot, an override was withdrawn, a rule was
-- edited). No reading carries the time of such a write, so an alarm it causes
-- opens no earlier than the mark (#3697).
ALTER TABLE public.system_event_rule_due ADD COLUMN IF NOT EXISTS by_change boolean NOT NULL DEFAULT false;

-- When the newest such write on a system was, kept once its mark is spent: a
-- rule with a sustain opens its alarm some time after.
CREATE TABLE IF NOT EXISTS public.system_event_rule_change (
    system_id uuid PRIMARY KEY REFERENCES public.system(id) ON DELETE CASCADE,
    changed_at timestamp with time zone NOT NULL
);

-- migrate:down

DROP TABLE IF EXISTS public.system_event_rule_change;
ALTER TABLE public.system_event_rule_due DROP COLUMN IF EXISTS by_change;

-- Back to one row per system: a system's marks fold into its oldest.
DELETE FROM public.system_event_rule_due d
 USING public.system_event_rule_due o
 WHERE o.system_id = d.system_id AND (o.marked_at, o.mark_id) < (d.marked_at, d.mark_id);
ALTER TABLE public.system_event_rule_due DROP CONSTRAINT IF EXISTS system_event_rule_due_pkey;
ALTER TABLE public.system_event_rule_due DROP COLUMN IF EXISTS mark_id;
ALTER TABLE public.system_event_rule_due ADD CONSTRAINT system_event_rule_due_pkey PRIMARY KEY (system_id);

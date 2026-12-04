-- migrate:up
-- #3103: a kept fold hour holds its hour's generation and its key's
-- series-gone generation apart, and is current only while both are
-- unchanged. A sequence value is taken when the statement runs, not when it
-- commits, so the greater of the two could hide a smaller one committed
-- later (a late sample's, landing after a series delete took a newer value).
-- The rows already kept compare their one value as the hour's, with no
-- series generation: a kept hour that no longer matches either is folded
-- again, which is all a mismatch costs.
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'calc_fold_hour' AND column_name = 'gen')
     AND NOT EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'calc_fold_hour' AND column_name = 'hour_gen') THEN
    ALTER TABLE public.calc_fold_hour RENAME COLUMN gen TO hour_gen;
  END IF;
END $$;
ALTER TABLE public.calc_fold_hour ADD COLUMN IF NOT EXISTS series_gen bigint DEFAULT 0 NOT NULL;
-- The generation prune asks whether any kept hour of an owner still needs a
-- generation, by owner and hour.
CREATE INDEX IF NOT EXISTS calc_fold_hour_owner_hour_idx ON public.calc_fold_hour (owner_id, hour);

-- migrate:down
DROP INDEX IF EXISTS public.calc_fold_hour_owner_hour_idx;
ALTER TABLE public.calc_fold_hour DROP COLUMN IF EXISTS series_gen;
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'calc_fold_hour' AND column_name = 'hour_gen')
     AND NOT EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'calc_fold_hour' AND column_name = 'gen') THEN
    ALTER TABLE public.calc_fold_hour RENAME COLUMN hour_gen TO gen;
  END IF;
END $$;

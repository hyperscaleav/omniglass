-- migrate:up
-- #3103: a kept fold partial covers a whole UTC day once the trend
-- compaction has closed every hour of it, and an hour otherwise, so a year's
-- fold keeps about 365 day rows and a day or two of hours rather than 8,784
-- hours. span_hours is 24 for a day, 1 for an hour. gens is the generations
-- of the span's hours when its data was read, each encoded gen * 32 + the
-- hour's offset in the span, ascending (empty when no hour of it was ever
-- dirtied): the row is current while that list is unchanged, each hour's
-- generation compared for equality, as hour_gen compared one hour's. A row
-- kept before this, its hour_gen dropped, is an hour with an empty list: it
-- matches only while its hour has no generation, and is folded again
-- otherwise.
ALTER TABLE public.calc_fold_hour ADD COLUMN IF NOT EXISTS span_hours smallint DEFAULT 1 NOT NULL;
ALTER TABLE public.calc_fold_hour ADD COLUMN IF NOT EXISTS gens bigint[] DEFAULT '{}' NOT NULL;
ALTER TABLE public.calc_fold_hour DROP COLUMN IF EXISTS hour_gen;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'calc_fold_hour_span_check') THEN
    ALTER TABLE public.calc_fold_hour ADD CONSTRAINT calc_fold_hour_span_check CHECK (span_hours IN (1, 24));
  END IF;
END $$;

-- migrate:down
-- A day row is no hour row: it goes rather than reading as its first hour
-- (the folds keep it again, an hour at a time). The kept rows are derived.
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = 'public' AND table_name = 'calc_fold_hour' AND column_name = 'span_hours') THEN
    DELETE FROM public.calc_fold_hour WHERE span_hours <> 1;
  END IF;
END $$;
ALTER TABLE public.calc_fold_hour DROP CONSTRAINT IF EXISTS calc_fold_hour_span_check;
ALTER TABLE public.calc_fold_hour ADD COLUMN IF NOT EXISTS hour_gen bigint DEFAULT 0 NOT NULL;
ALTER TABLE public.calc_fold_hour DROP COLUMN IF EXISTS gens;
ALTER TABLE public.calc_fold_hour DROP COLUMN IF EXISTS span_hours;

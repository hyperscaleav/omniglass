-- migrate:up
-- #3170: a trend row says when in its hour its first and last samples fell, so
-- a fold over a window (rate: last less first over the seconds between them)
-- and a read placing one series' hour against another's samples order them
-- exactly. Null on an hour folded before this migration: a reader takes the
-- hour's start and end for it. ADR-3170.
ALTER TABLE public.metric_trend ADD COLUMN IF NOT EXISTS first_ts timestamp with time zone;
ALTER TABLE public.metric_trend ADD COLUMN IF NOT EXISTS last_ts timestamp with time zone;

-- migrate:down
ALTER TABLE public.metric_trend DROP COLUMN IF EXISTS last_ts;
ALTER TABLE public.metric_trend DROP COLUMN IF EXISTS first_ts;

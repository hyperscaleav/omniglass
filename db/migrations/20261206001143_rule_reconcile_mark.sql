-- migrate:up
-- Where the event rule reconcile has read to (#3268): the sample ids, per lane,
-- that its last two passes read up to. The reconcile runs on one server at a
-- time (the clock's lease), so the server that takes the lease from a dead one
-- resumes from these marks instead of a bounded lookback from the newest
-- sample, and a lapse of passes never leaves drift unread. One row: the
-- deployment has one reconcile.
CREATE TABLE IF NOT EXISTS public.rule_reconcile_mark (
    only_row          boolean     PRIMARY KEY DEFAULT true CHECK (only_row),
    older_property_id bigint      NOT NULL,
    older_metric_id   bigint      NOT NULL,
    newer_property_id bigint      NOT NULL,
    newer_metric_id   bigint      NOT NULL,
    updated_at        timestamptz NOT NULL DEFAULT now()
);

-- migrate:down
DROP TABLE IF EXISTS public.rule_reconcile_mark;

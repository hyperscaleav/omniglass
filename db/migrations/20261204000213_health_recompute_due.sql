-- migrate:up

-- #3102 (epic #2895, ADR-2895): a component whose open alarm was rooted by a
-- write that must not wait on health locks (an outage raise adopting its
-- dependents' alarms inside an ingest, the delivery tick rooting a queued
-- raise) is marked here, and the rule sweep recomputes its health, cause
-- included, in a transaction of its own. No key and no foreign key, so a
-- mark is a plain insert that never waits on another writer; the sweep
-- reads a component's marks once, however many.
CREATE TABLE IF NOT EXISTS public.health_recompute_due (
    component_id uuid NOT NULL,
    marked_at timestamp with time zone NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS health_recompute_due_component_idx ON public.health_recompute_due (component_id);

-- migrate:down

DROP TABLE IF EXISTS public.health_recompute_due;

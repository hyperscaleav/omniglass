-- migrate:up
-- #2903 (ADR-2877 point 7): an endpoint's delete removes its table_read and
-- table_instance rows (the cascade #2886 made), and retention
-- (PruneEndedInstances) walks the ended table_instance rows to drop a table
-- instance's series, so the series of every instance a deleted endpoint read
-- were left for ever. The delete now records each such instance here first:
-- the component, the instance and the source (the endpoint's name, the
-- series' own key), with the instant it ended (the instance's own end when it
-- had ended, else the delete). Retention reads this beside table_instance and
-- drops the series, its observed properties and the record once the raw
-- samples are gone and the instant is past its cutoff.
CREATE TABLE IF NOT EXISTS public.deleted_endpoint_instance (
    component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    instance text NOT NULL,
    source text NOT NULL,
    ended_at timestamp with time zone NOT NULL,
    PRIMARY KEY (component_id, instance, source)
);

CREATE INDEX IF NOT EXISTS deleted_endpoint_instance_ended_idx
    ON public.deleted_endpoint_instance USING btree (ended_at);

-- migrate:down
DROP TABLE IF EXISTS public.deleted_endpoint_instance;

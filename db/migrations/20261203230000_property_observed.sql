-- migrate:up

-- When each observed property series last saw its value (#3091). A series is
-- the transition guard's (owner, type, instance, provenance, observer), and
-- the guard writes a row only when the value changes, so a row's own ts says
-- when the value last changed; this says when it was last observed, changed or
-- not. The ingest stamps every series a batch carries, under the series lock
-- the guard already holds, in one multi-row upsert, skipping a series stamped
-- within a few seconds, so a value is stamped only when it was delivered: a
-- partial poll stamps what it read, and a fanned value whose owner dropped out
-- of its conduit's response is not stamped.
--
-- observer is the row's source, or for a fanned row its conduit's uuid and
-- endpoint (so a renamed conduit keeps one stamp, as it keeps one perspective).
-- The owner is the property row's arc, one column per kind, so deleting the
-- owner deletes its stamps; owner_id is whichever is set.
CREATE TABLE IF NOT EXISTS public.property_observed (
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    location_id uuid REFERENCES public.location(id) ON DELETE CASCADE,
    outpost_id uuid REFERENCES public.outpost(user_id) ON DELETE CASCADE,
    owner_id uuid GENERATED ALWAYS AS (coalesce(component_id, system_id, location_id, outpost_id)) STORED NOT NULL,
    property_type_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    instance text NOT NULL,
    provenance text NOT NULL,
    observer text NOT NULL,
    observed_at timestamp with time zone NOT NULL,
    CONSTRAINT property_observed_owner_arc_check CHECK (num_nonnulls(component_id, system_id, location_id, outpost_id) = 1),
    PRIMARY KEY (owner_id, property_type_id, instance, provenance, observer)
);

-- An owner's delete cascades by each arc column.
CREATE INDEX IF NOT EXISTS property_observed_component_idx ON public.property_observed (component_id) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_observed_system_idx ON public.property_observed (system_id) WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_observed_location_idx ON public.property_observed (location_id) WHERE location_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_observed_outpost_idx ON public.property_observed (outpost_id) WHERE outpost_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS property_observed_type_idx ON public.property_observed (property_type_id);

-- migrate:down

DROP TABLE IF EXISTS public.property_observed;

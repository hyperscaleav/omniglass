-- migrate:up

-- The values an owner lost with a link (#4369). When a link ends, or the service
-- behind it is deleted, and nothing else gives the owner a value of a type at that
-- instance, a row here says so. What a rule held on that value from before then is let go of. It is
-- written with the change itself, since later nobody can tell why a value is
-- missing: the rows may be gone, or the value may just be old.
--
-- A calculated value whose every input was lost is lost too. Its value stays, as
-- all history does, and ended_through says up to when the owner's values of the
-- type are over. One that comes later counts.
--
-- There is a row only for a value that was lost, so the table is small and most
-- reads of it find nothing.
CREATE TABLE IF NOT EXISTS public.value_lost (
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    owner_id uuid GENERATED ALWAYS AS (coalesce(component_id, system_id)) STORED NOT NULL,
    metric_type_id uuid REFERENCES public.metric_type(id) ON DELETE CASCADE,
    property_type_id uuid REFERENCES public.property_type(id) ON DELETE CASCADE,
    type_id uuid GENERATED ALWAYS AS (coalesce(metric_type_id, property_type_id)) STORED NOT NULL,
    instance text NOT NULL DEFAULT '',
    said_at timestamp with time zone NOT NULL,
    lost_at timestamp with time zone NOT NULL DEFAULT 'infinity',
    ended_through timestamp with time zone,
    CONSTRAINT value_lost_owner_arc_check CHECK (num_nonnulls(component_id, system_id) = 1),
    CONSTRAINT value_lost_type_arc_check CHECK (num_nonnulls(metric_type_id, property_type_id) = 1),
    PRIMARY KEY (owner_id, type_id, instance)
);

-- What a delete of the owner or the type cascades by.
CREATE INDEX IF NOT EXISTS value_lost_component_idx ON public.value_lost (component_id) WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS value_lost_system_idx ON public.value_lost (system_id) WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS value_lost_metric_type_idx ON public.value_lost (metric_type_id) WHERE metric_type_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS value_lost_property_type_idx ON public.value_lost (property_type_id) WHERE property_type_id IS NOT NULL;

-- When a rule was last seen to stand on what is left without a value that was lost,
-- so what it holds is not taken for having stood on that value (#4369).
ALTER TABLE public.system_event_rule_firing ADD COLUMN IF NOT EXISTS kept_at timestamp with time zone;

-- Which inputs a calc rule had no value of when it was last worked out, a link having
-- taken it (#4369). One that did still have a value then, and has none now, did not
-- lose it to that link. Null is not known.
ALTER TABLE public.component_calc_rule_state ADD COLUMN IF NOT EXISTS removed jsonb;
ALTER TABLE public.system_calc_rule_state ADD COLUMN IF NOT EXISTS removed jsonb;

-- migrate:down

ALTER TABLE public.system_calc_rule_state DROP COLUMN IF EXISTS removed;
ALTER TABLE public.component_calc_rule_state DROP COLUMN IF EXISTS removed;
ALTER TABLE public.system_event_rule_firing DROP COLUMN IF EXISTS kept_at;
DROP TABLE IF EXISTS public.value_lost;

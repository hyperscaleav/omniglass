-- migrate:up

-- #4170 (epic #3331, ADR-4170): health changes in a table of their own, kept for
-- as long as their owner exists. Until now they were rows of property, which
-- retention empties after 90 days by default. No retention pass touches this
-- table. One row each time an owner's health, its cause or its root alarm
-- changes. Its size follows how often things break, not how often they are
-- read.
--
-- id orders the rows of one owner: the health write holds that owner's lock from
-- before the id is taken until it commits. ts is what the server's clock said and
-- is never changed, so after a clock step it can disagree with that order. A
-- reader takes the earliest ts among a row and its owner's later rows
-- (healthHistory in internal/storage).
--
-- An owner is a component, a system, a location, or the fleet, which is one owner
-- and so has no id. Nothing writes a location's or the fleet's rows yet: a
-- location has only the rows the next migration copies. Another kind of owner is
-- one more column and one more line of the check. The next migration also adds the
-- foreign keys, by which a deleted owner's rows go with it, and the indexes: both
-- are much cheaper to add to rows already copied.
--
-- value has no check, as property.value has none: old history holds values this
-- version no longer writes (incomplete), and an upgrade must carry them.
-- root_alarm_id has no foreign key, as on property (#3102): a health write takes
-- no lock on the root alarm's row, and a root deleted with its component leaves an
-- id that reads as no root.
CREATE TABLE IF NOT EXISTS public.health_transition (
    id bigint GENERATED ALWAYS AS IDENTITY,
    ts timestamp with time zone NOT NULL,
    owner_kind text NOT NULL,
    component_id uuid,
    system_id uuid,
    location_id uuid,
    value text NOT NULL,
    cause text,
    root_alarm_id uuid,
    CONSTRAINT health_transition_pkey PRIMARY KEY (id),
    CONSTRAINT health_transition_owner_kind_check CHECK (owner_kind = ANY (ARRAY['component'::text, 'system'::text, 'location'::text, 'fleet'::text])),
    CONSTRAINT health_transition_owner_arc_check CHECK (
        num_nonnulls(component_id, system_id, location_id) = CASE WHEN owner_kind = 'fleet' THEN 0 ELSE 1 END
        AND CASE owner_kind
            WHEN 'component' THEN component_id IS NOT NULL
            WHEN 'system' THEN system_id IS NOT NULL
            WHEN 'location' THEN location_id IS NOT NULL
            ELSE true END),
    CONSTRAINT health_transition_cause_check CHECK (
        (cause IS NULL OR cause = ANY (ARRAY['own'::text, 'impacted'::text]))
        AND (root_alarm_id IS NULL OR cause IS NOT NULL))
);

-- migrate:down

DROP TABLE IF EXISTS public.health_transition;

-- migrate:up

-- The durable due mark of a component event rule (#3309, #3249): a landing
-- writes one per series a rule reads, in the landing's own transaction, and
-- the evaluation pipeline on the series' owner judges the series and spends
-- the mark. The mark keeps the newest sample time landed (ts), so a landing
-- that arrives while a judgment is in flight leaves its mark for the next
-- drain, and the time it was last marked (marked_at), which the backstop
-- reads to find a mark whose wake-up was lost. owner_key is the key of the
-- component's evaluation owner, as the application's ownerKeySQL says (its
-- primary system's, else its location's, else the fleet's), written with
-- every mark and re-keyed in the moving write's transaction, so a replica's
-- claim of the keys it holds is a search of an index (as
-- component_calc_rule_pending's, #3322). A mark is derived state: it dies
-- with its component.
CREATE TABLE IF NOT EXISTS public.component_event_due (
    component_id uuid NOT NULL REFERENCES public.component (id) ON DELETE CASCADE,
    lane text NOT NULL,
    key text NOT NULL,
    instance text NOT NULL,
    source text NOT NULL,
    ts timestamptz NOT NULL,
    marked_at timestamptz NOT NULL,
    owner_key text NOT NULL,
    PRIMARY KEY (component_id, lane, key, instance, source)
);
CREATE INDEX IF NOT EXISTS component_event_due_owner_idx ON public.component_event_due (owner_key, marked_at);

-- migrate:down

DROP INDEX IF EXISTS public.component_event_due_owner_idx;
DROP TABLE IF EXISTS public.component_event_due;

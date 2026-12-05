-- migrate:up

-- What is wrong inside a simulated component (#3175, ADR-3175): the named
-- faults its family declares (lamp-near-end, no-sync), each with the input it
-- is on when it takes one, planted beside the link's impairment. The simulator
-- holds them as pins on the component's state. A JSON array of {name, input};
-- empty is none, and a row with no link impairment and no faults is a healthy
-- component, which has no row.
ALTER TABLE public.sim_impairment ADD COLUMN IF NOT EXISTS faults jsonb NOT NULL DEFAULT '[]'::jsonb;

-- migrate:down

ALTER TABLE public.sim_impairment DROP COLUMN IF EXISTS faults;

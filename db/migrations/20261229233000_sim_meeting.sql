-- migrate:up

-- A meeting a person started in a simulated room (#4301): how it came to be,
-- how many people are in it, and when it runs, on the simulated world's clock.
-- The simulators lay these over the calendar they work out, so every device in
-- the room acts it out. A room is named as the lab's world names it, since a
-- world is a file and not rows here. One that ends as it starts holds nobody:
-- it is how a person ends a meeting of the calendar's own. Only a lab has any.
CREATE TABLE IF NOT EXISTS public.sim_meeting (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    site text NOT NULL,
    building text NOT NULL,
    room text NOT NULL,
    origin text NOT NULL CHECK (origin IN ('booked', 'walk-in')),
    attendees integer NOT NULL CHECK (attendees BETWEEN 0 AND 1000),
    started_at timestamp with time zone NOT NULL,
    ends_at timestamp with time zone NOT NULL CHECK (ends_at >= started_at),
    created_at timestamp with time zone NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sim_meeting_created_at_idx ON public.sim_meeting (created_at);

-- migrate:down

DROP TABLE IF EXISTS public.sim_meeting;

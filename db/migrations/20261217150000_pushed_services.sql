-- migrate:up

-- Services that push their data (#3633, Epic #3624): when each was last
-- heard, and since when the server has been waiting to hear from it.

-- When a component last pushed a batch that landed, by the server's clock,
-- coalesced as endpoint_live is so a push pays one statement. A component
-- that only pushes has no endpoint, so this is its only last-seen time.
CREATE TABLE IF NOT EXISTS public.component_push_live (
    component_id uuid PRIMARY KEY REFERENCES public.component(id) ON DELETE CASCADE,
    last_pushed_at timestamp with time zone NOT NULL
);

-- The components whose driver says how often they must push (expect_every),
-- and the time the server started waiting for each. Silence counts from the
-- later of this and the last push, so a new service, and one that was well
-- when no server was listening, each get one whole expect_every.
CREATE TABLE IF NOT EXISTS public.pushed_component_watch (
    component_id uuid PRIMARY KEY REFERENCES public.component(id) ON DELETE CASCADE,
    waiting_since timestamp with time zone NOT NULL
);

-- migrate:down

DROP TABLE IF EXISTS public.pushed_component_watch;
DROP TABLE IF EXISTS public.component_push_live;

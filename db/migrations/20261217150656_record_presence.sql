-- migrate:up

-- Whether a service still lists each record it reported (#3633, Epic #3624).
-- A record is missing since the first complete read of the service's list
-- that left it out, or since it was not reported for as long as its driver's
-- record_every. It is cleared when the record is reported again. Kept on the
-- same row as the last-reported time, which ingest already stamps.
ALTER TABLE public.observation_relationship_live ADD COLUMN IF NOT EXISTS missing_since timestamp with time zone;

-- The listed-by-service the server last wrote for this record (live, missing or
-- ended), so a pass writes the property only when the presence changes.
ALTER TABLE public.observation_relationship_live ADD COLUMN IF NOT EXISTS presence_written text;

-- The missing records are few, and the pass that writes their presence reads
-- them by this.
CREATE INDEX IF NOT EXISTS observation_relationship_live_missing_idx
    ON public.observation_relationship_live (relationship_id) WHERE missing_since IS NOT NULL;

-- What the server last wrote as listed-by-service for one owner and one service
-- (#3633). The property has one value for each owner and service, however many
-- records the service has about that owner, so this holds the instance it was
-- written under (the service's name then) and the value. A renamed service
-- finds the old instance here and ends it; a purged relationship leaves a
-- value here that is ended. Neither id is a foreign key: a deleted service or
-- owner must leave its row behind, so the pass can end the value of a service
-- that is gone, and then drop the row.
CREATE TABLE IF NOT EXISTS public.record_presence_state (
    service_id uuid NOT NULL,
    owner_id uuid NOT NULL,
    owner_kind text NOT NULL CHECK (owner_kind IN ('component', 'system')),
    instance text NOT NULL,
    presence text NOT NULL CHECK (presence IN ('live', 'missing', 'ended')),
    PRIMARY KEY (service_id, owner_id)
);
CREATE INDEX IF NOT EXISTS record_presence_state_open_idx ON public.record_presence_state (service_id) WHERE presence <> 'ended';

-- The services whose records can go missing with time (their driver declares
-- record_every). unheard_since is set while the service is not heard (it has
-- an open outage alarm, or its endpoint reads down): no record goes missing
-- because of time then. resumed_at is when the service was last heard again
-- after that, or when the server last came back after nobody was listening,
-- so each record has a whole record_every to be reported again.
CREATE TABLE IF NOT EXISTS public.record_presence_watch (
    component_id uuid PRIMARY KEY REFERENCES public.component(id) ON DELETE CASCADE,
    unheard_since timestamp with time zone,
    resumed_at timestamp with time zone
);

-- When the time pass last ran, by the database's clock. One row. A gap much
-- longer than the pass's own interval is time when no server was listening.
CREATE TABLE IF NOT EXISTS public.record_presence_pass (
    only_row boolean PRIMARY KEY DEFAULT true CHECK (only_row),
    checked_at timestamp with time zone NOT NULL
);

-- migrate:down

DROP TABLE IF EXISTS public.record_presence_state;
DROP TABLE IF EXISTS public.record_presence_pass;
DROP TABLE IF EXISTS public.record_presence_watch;
DROP INDEX IF EXISTS public.observation_relationship_live_missing_idx;
-- The two columns stay. Nothing reads them once this is rolled back, and
-- dropping them would leave a gap in the table's column numbers, so a database
-- that took this migration late would differ from a fresh one.

-- migrate:up

-- Whether a service links the first match of each of its records by itself
-- (#3889). On, a record that fits one component or system links to it. Off,
-- the record waits in Approvals, and nothing comes through until someone
-- approves it. A constant default, so adding it rewrites no row.
ALTER TABLE public.component ADD COLUMN IF NOT EXISTS link_matches_automatically boolean NOT NULL DEFAULT true;

-- A record's first match that waits: it fits one component or system, has no
-- link, and its service does not link matches automatically. It sits beside
-- moved, so Approvals reads every record that waits by one partial index.
ALTER TABLE public.service_record ADD COLUMN IF NOT EXISTS first_match boolean NOT NULL DEFAULT false;

DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared') OR moved OR first_match;

-- A service that starts to link matches automatically links the first matches
-- that wait: the matching pass looks at each of them again. One statement, by
-- the index above.
CREATE OR REPLACE FUNCTION public.match_due_first_matches() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (service_id, key_id, value)
  SELECT s.service_id, s.key_id, s.value FROM public.service_record s WHERE s.service_id = NEW.id AND s.first_match;
  RETURN NULL;
END
$f$;
DROP TRIGGER IF EXISTS match_due_first_matches ON public.component;
CREATE TRIGGER match_due_first_matches AFTER UPDATE OF link_matches_automatically ON public.component
  FOR EACH ROW WHEN (NEW.link_matches_automatically AND NOT OLD.link_matches_automatically)
  EXECUTE FUNCTION public.match_due_first_matches();

-- migrate:down

DROP TRIGGER IF EXISTS match_due_first_matches ON public.component;
DROP FUNCTION IF EXISTS public.match_due_first_matches();
DROP INDEX IF EXISTS public.service_record_waiting_idx;
CREATE INDEX IF NOT EXISTS service_record_waiting_idx ON public.service_record (service_id) WHERE outcome IN ('several', 'shared') OR moved;
ALTER TABLE public.service_record DROP COLUMN IF EXISTS first_match;
ALTER TABLE public.component DROP COLUMN IF EXISTS link_matches_automatically;

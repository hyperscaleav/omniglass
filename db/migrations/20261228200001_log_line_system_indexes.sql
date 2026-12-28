-- migrate:up

-- The check of a system's log lines (#3772). It reads the whole table once, with
-- reads and writes going on. The indexes follow, one to a migration and built
-- CONCURRENTLY, so no landing or read of log_line waits on a build.
ALTER TABLE public.log_line VALIDATE CONSTRAINT log_line_subject_check;

-- migrate:down

SELECT 1;

-- migrate:up

-- A log line can be about a system (#3772), as a value and an event can: a
-- service's record linked to a system gives its lines that system.
--
-- No stored line moves: a line stored before this stays where it is. The add
-- rewrites nothing and the check is not read against the rows until the next
-- migration, so this holds the table only for a moment.
ALTER TABLE public.log_line ADD COLUMN IF NOT EXISTS system_id uuid REFERENCES public.system(id) ON DELETE CASCADE;

ALTER TABLE public.log_line DROP CONSTRAINT IF EXISTS log_line_subject_check;
ALTER TABLE public.log_line ADD CONSTRAINT log_line_subject_check CHECK (
  num_nonnulls(component_id, system_id) <= 1 AND num_nonnulls(component_id, system_id, record_id) >= 1) NOT VALID;

-- migrate:down

-- A system's line goes back to where it was kept before: with its record, or
-- on the component that reported it. None is deleted.
UPDATE public.log_line SET system_id = NULL, component_id = CASE WHEN record_id IS NULL THEN upstream_component_id END
  WHERE system_id IS NOT NULL;
ALTER TABLE public.log_line DROP CONSTRAINT IF EXISTS log_line_subject_check;
ALTER TABLE public.log_line ADD CONSTRAINT log_line_subject_check CHECK (component_id IS NOT NULL OR record_id IS NOT NULL);
ALTER TABLE public.log_line DROP COLUMN IF EXISTS system_id;

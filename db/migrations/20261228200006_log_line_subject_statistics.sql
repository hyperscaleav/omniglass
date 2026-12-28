-- migrate:up

-- The planner's count of lines about something now counts a system too (#3772).
DROP STATISTICS IF EXISTS public.log_line_subject_count;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id, system_id)) FROM public.log_line;

-- migrate:down

DROP STATISTICS IF EXISTS public.log_line_subject_count;
CREATE STATISTICS IF NOT EXISTS public.log_line_subject_count ON (num_nonnulls(component_id)) FROM public.log_line;

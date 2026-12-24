-- migrate:up

-- A one-time backfill (#3820). Each record that already holds a stored value of
-- any kind is marked as having sent one, so the landing's sweep keeps it for the
-- record retention. Running it twice marks the same records.
UPDATE public.service_record s SET sent_value = true
WHERE NOT s.sent_value AND (EXISTS (SELECT 1 FROM public.metric_series v WHERE v.record_id = s.id)
  OR EXISTS (SELECT 1 FROM public.property v WHERE v.record_id = s.id)
  OR EXISTS (SELECT 1 FROM public.event v WHERE v.record_id = s.id)
  OR EXISTS (SELECT 1 FROM public.log_line v WHERE v.record_id = s.id));

-- migrate:down

-- Nothing to undo: the column goes with the migration that added it.
SELECT 1;

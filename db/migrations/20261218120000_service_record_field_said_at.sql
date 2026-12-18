-- migrate:up

-- When a kept value was last heard (#3760). It is set when the value is
-- written, and again when the same value is heard after ten minutes, so a
-- value a service keeps sending reads as current and one it stopped sending
-- reads as old, without a write for every sample.
ALTER TABLE public.service_record_field ADD COLUMN IF NOT EXISTS said_at timestamp with time zone NOT NULL DEFAULT now();

-- migrate:down

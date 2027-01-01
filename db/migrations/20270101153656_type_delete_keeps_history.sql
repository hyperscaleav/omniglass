-- migrate:up

-- A metric or property type with stored values is not deleted (#4550,
-- ADR-4550). These keys deleted the history along with the type; now they
-- refuse. The rows already held them, so each is added NOT VALID, which reads
-- nothing, and the next migration validates it under a lock that lets reads and
-- writes through.

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'metric_series_metric_type_id_fkey' AND confdeltype = 'r') THEN
    ALTER TABLE public.metric_series DROP CONSTRAINT IF EXISTS metric_series_metric_type_id_fkey;
    ALTER TABLE public.metric_series ADD CONSTRAINT metric_series_metric_type_id_fkey
      FOREIGN KEY (metric_type_id) REFERENCES public.metric_type(id) ON DELETE RESTRICT NOT VALID;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'property_property_type_id_fkey' AND confdeltype = 'r') THEN
    ALTER TABLE public.property DROP CONSTRAINT IF EXISTS property_property_type_id_fkey;
    ALTER TABLE public.property ADD CONSTRAINT property_property_type_id_fkey
      FOREIGN KEY (property_type_id) REFERENCES public.property_type(id) ON DELETE RESTRICT NOT VALID;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'property_state_trend_property_type_id_fkey' AND confdeltype = 'r') THEN
    ALTER TABLE public.property_state_trend DROP CONSTRAINT IF EXISTS property_state_trend_property_type_id_fkey;
    ALTER TABLE public.property_state_trend ADD CONSTRAINT property_state_trend_property_type_id_fkey
      FOREIGN KEY (property_type_id) REFERENCES public.property_type(id) ON DELETE RESTRICT NOT VALID;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'service_record_field_metric_type_id_fkey' AND confdeltype = 'r') THEN
    ALTER TABLE public.service_record_field DROP CONSTRAINT IF EXISTS service_record_field_metric_type_id_fkey;
    ALTER TABLE public.service_record_field ADD CONSTRAINT service_record_field_metric_type_id_fkey
      FOREIGN KEY (metric_type_id) REFERENCES public.metric_type(id) ON DELETE RESTRICT NOT VALID;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'service_record_field_property_type_id_fkey' AND confdeltype = 'r') THEN
    ALTER TABLE public.service_record_field DROP CONSTRAINT IF EXISTS service_record_field_property_type_id_fkey;
    ALTER TABLE public.service_record_field ADD CONSTRAINT service_record_field_property_type_id_fkey
      FOREIGN KEY (property_type_id) REFERENCES public.property_type(id) ON DELETE RESTRICT NOT VALID;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'service_record_key_id_fkey' AND confdeltype = 'r') THEN
    ALTER TABLE public.service_record DROP CONSTRAINT IF EXISTS service_record_key_id_fkey;
    ALTER TABLE public.service_record ADD CONSTRAINT service_record_key_id_fkey
      FOREIGN KEY (key_id) REFERENCES public.property_type(id) ON DELETE RESTRICT NOT VALID;
  END IF;
END $$;

-- migrate:down

DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'metric_series_metric_type_id_fkey' AND confdeltype = 'c') THEN
    ALTER TABLE public.metric_series DROP CONSTRAINT IF EXISTS metric_series_metric_type_id_fkey;
    ALTER TABLE public.metric_series ADD CONSTRAINT metric_series_metric_type_id_fkey
      FOREIGN KEY (metric_type_id) REFERENCES public.metric_type(id) ON DELETE CASCADE;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'property_property_type_id_fkey' AND confdeltype = 'c') THEN
    ALTER TABLE public.property DROP CONSTRAINT IF EXISTS property_property_type_id_fkey;
    ALTER TABLE public.property ADD CONSTRAINT property_property_type_id_fkey
      FOREIGN KEY (property_type_id) REFERENCES public.property_type(id) ON DELETE CASCADE;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'property_state_trend_property_type_id_fkey' AND confdeltype = 'c') THEN
    ALTER TABLE public.property_state_trend DROP CONSTRAINT IF EXISTS property_state_trend_property_type_id_fkey;
    ALTER TABLE public.property_state_trend ADD CONSTRAINT property_state_trend_property_type_id_fkey
      FOREIGN KEY (property_type_id) REFERENCES public.property_type(id) ON DELETE CASCADE;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'service_record_field_metric_type_id_fkey' AND confdeltype = 'c') THEN
    ALTER TABLE public.service_record_field DROP CONSTRAINT IF EXISTS service_record_field_metric_type_id_fkey;
    ALTER TABLE public.service_record_field ADD CONSTRAINT service_record_field_metric_type_id_fkey
      FOREIGN KEY (metric_type_id) REFERENCES public.metric_type(id) ON DELETE CASCADE;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'service_record_field_property_type_id_fkey' AND confdeltype = 'c') THEN
    ALTER TABLE public.service_record_field DROP CONSTRAINT IF EXISTS service_record_field_property_type_id_fkey;
    ALTER TABLE public.service_record_field ADD CONSTRAINT service_record_field_property_type_id_fkey
      FOREIGN KEY (property_type_id) REFERENCES public.property_type(id) ON DELETE CASCADE;
  END IF;
END $$;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'service_record_key_id_fkey' AND confdeltype = 'c') THEN
    ALTER TABLE public.service_record DROP CONSTRAINT IF EXISTS service_record_key_id_fkey;
    ALTER TABLE public.service_record ADD CONSTRAINT service_record_key_id_fkey
      FOREIGN KEY (key_id) REFERENCES public.property_type(id) ON DELETE CASCADE;
  END IF;
END $$;

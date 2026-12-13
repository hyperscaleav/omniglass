-- migrate:up

-- A product says which cloud drivers also feed it (#3562, ADR-3556). A device's
-- own driver collects from the device. A cloud driver runs on a cloud
-- component and names many devices at once, each by an ID in that cloud. A
-- feed line names the cloud driver and the match key (a registered property
-- type, for example ucc-device-id) the cloud names the product's devices by.
-- One line per cloud driver on a product. Deleting the product deletes its
-- lines; a driver or a match key a line still uses cannot be deleted from
-- under it.
CREATE TABLE IF NOT EXISTS public.product_cloud_feed (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    product_id uuid NOT NULL REFERENCES public.product(id) ON DELETE CASCADE,
    driver_id uuid NOT NULL REFERENCES public.driver(id) ON DELETE RESTRICT,
    property_type_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE RESTRICT,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT product_cloud_feed_product_driver_key UNIQUE (product_id, driver_id)
);

CREATE INDEX IF NOT EXISTS product_cloud_feed_driver_idx ON public.product_cloud_feed (driver_id);
CREATE INDEX IF NOT EXISTS product_cloud_feed_property_type_idx ON public.product_cloud_feed (property_type_id);

-- migrate:down

DROP TABLE IF EXISTS public.product_cloud_feed;

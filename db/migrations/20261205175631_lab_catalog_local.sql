-- migrate:up
-- The lab's catalog leaves the boot seed (ADR-3250): the fictional
-- omniglass-lab vendors, products and drivers are a lab's own rows now,
-- written as local by the lab's seed, and a release no longer upserts them
-- into every install. An install the earlier boot seed planted them in still
-- holds them as builtin rows, which nothing would ever update or withdraw.
--
-- This one-time backfill takes each of them out of builtin:
--   - a row nothing of the operator's names is deleted;
--   - a row the operator's data names (a component of the product, a
--     standard's slot accepting it, an operator product built on it or made by
--     the vendor or collected by the driver, an endpoint attached through the
--     driver, an operator's delayed command type whose only table read is the
--     driver's) moves to local in place, keeping its uuid, so nothing that names
--     it dangles and a lab's next seed finds it as its own;
--   - where a local row of the same name already holds the name, the
--     operator's data is repointed at that row and the builtin one deleted, as
--     the name already resolved to the local row along the search path.
-- The names are this release's lab catalog, frozen here: the backfill runs
-- once. Idempotent: a re-run finds no builtin row of these names.

CREATE TEMP TABLE lab_catalog_name (catalog text NOT NULL, name text NOT NULL) ON COMMIT DROP;
INSERT INTO lab_catalog_name (catalog, name)
SELECT 'vendor', unnest(ARRAY[
    'basalt', 'boreal', 'ferrite', 'gantry', 'kestrel', 'lyra', 'meridian',
    'newtron', 'polaris', 'shinra-cloud', 'tessellate'])
UNION ALL
SELECT 'product', unnest(ARRAY[
    'boreal-edge-55', 'boreal-edge-65', 'boreal-edge-75', 'boreal-edge-86',
    'boreal-edge-98', 'boreal-beam-340', 'boreal-cast-m1', 'kestrel-vroom',
    'kestrel-relay-c1', 'kestrel-gaze-p2', 'kestrel-folio-d4', 'lyra-arc-a2',
    'lyra-hx-1', 'lyra-gn-12', 'lyra-assist-t1', 'meridian-mx-84',
    'meridian-xl-1', 'newtron-panel-7', 'newtron-slate-5', 'newtron-core-3',
    'ferrite-pdu-4c', 'gantry-poe-8', 'gantry-poe-24', 'gantry-poe-48',
    'polaris-dsp-16', 'polaris-amp-4100', 'polaris-sky-c6',
    'tessellate-census-c1', 'ucc-platform', 'recording-service',
    'scheduling-service', 'shinra-capture-c2', 'basalt-lectern-l2'])
UNION ALL
SELECT 'driver', unnest(ARRAY[
    'lyra-arc-snmp', 'lyra-hx-snmp', 'meridian-mx-snmp', 'meridian-xl-snmp',
    'boreal-beam-snmp', 'boreal-edge-snmp', 'polaris-amp-snmp',
    'polaris-dsp-snmp', 'ferrite-pdu-snmp', 'gantry-poe-snmp',
    'ferrite-pdu-api', 'kestrel-api', 'kestrel-relay-api', 'kestrel-gaze-api',
    'kestrel-folio-api', 'kestrel-ws', 'newtron-panel-nvp', 'newtron-core-nvp',
    'newtron-slate-nvp', 'newtron-nvp-telnet', 'newtron-nvp-ssh',
    'newtron-nvp-tls', 'newtron-nvp-udp', 'tessellate-census-http',
    'tessellate-census-feed', 'boreal-cast-api', 'recording-service-api',
    'shinra-capture-api', 'basalt-agent-api', 'lyra-assist-api',
    'newtron-panel-web', 'boreal-edge-web', 'ucc-webhook',
    'scheduling-service-api', 'ucc-rooms']);

-- The builtin rows of the lab's names, each marked kept when operator data
-- names it.
CREATE TEMP TABLE lab_catalog_row (catalog text NOT NULL, id uuid NOT NULL, name text NOT NULL, kept boolean NOT NULL DEFAULT false) ON COMMIT DROP;
INSERT INTO lab_catalog_row (catalog, id, name)
SELECT 'vendor', t.id, t.name FROM vendor t JOIN lab_catalog_name n ON n.catalog = 'vendor' AND n.name = t.name WHERE t.namespace = 'builtin'
UNION ALL
SELECT 'product', t.id, t.name FROM product t JOIN lab_catalog_name n ON n.catalog = 'product' AND n.name = t.name WHERE t.namespace = 'builtin'
UNION ALL
SELECT 'driver', t.id, t.name FROM driver t JOIN lab_catalog_name n ON n.catalog = 'driver' AND n.name = t.name WHERE t.namespace = 'builtin';

-- A product is kept when a component is of it, a standard's slot accepts it,
-- or a product outside this set is built on it.
UPDATE lab_catalog_row r SET kept = true
 WHERE r.catalog = 'product'
   AND (EXISTS (SELECT 1 FROM component c WHERE c.product_id = r.id)
        OR EXISTS (SELECT 1 FROM system_slot_product s WHERE s.product_id = r.id)
        OR EXISTS (SELECT 1 FROM product q WHERE q.parent_product_id = r.id
                    AND q.id NOT IN (SELECT id FROM lab_catalog_row WHERE catalog = 'product')));

-- A kept row whose name a local row already holds is not moved: the
-- operator's data is repointed at the local row, which the name already
-- resolved to, and the builtin row goes with the rest.
CREATE TEMP TABLE lab_catalog_repoint (from_id uuid NOT NULL, to_id uuid NOT NULL) ON COMMIT DROP;
INSERT INTO lab_catalog_repoint (from_id, to_id)
SELECT r.id, l.id FROM lab_catalog_row r JOIN product l ON l.namespace = 'local' AND l.name = r.name
 WHERE r.catalog = 'product' AND r.kept;
UPDATE component c SET product_id = m.to_id FROM lab_catalog_repoint m WHERE c.product_id = m.from_id;
-- A slot already accepting the local product keeps the one line it has.
DELETE FROM system_slot_product s USING lab_catalog_repoint m
 WHERE s.product_id = m.from_id
   AND EXISTS (SELECT 1 FROM system_slot_product o WHERE o.slot_id = s.slot_id AND o.product_id = m.to_id);
UPDATE system_slot_product s SET product_id = m.to_id FROM lab_catalog_repoint m WHERE s.product_id = m.from_id;
UPDATE product q SET parent_product_id = m.to_id FROM lab_catalog_repoint m WHERE q.parent_product_id = m.from_id;
UPDATE lab_catalog_row r SET kept = false FROM lab_catalog_repoint m WHERE m.from_id = r.id;
TRUNCATE lab_catalog_repoint;

-- A driver is kept when an endpoint is attached through it, a product that
-- stays names it (a kept product, or one outside this set), or it reads as a
-- table the target of an operator's command type that delays its settlement
-- and no driver outside this set reads that target so: the delay was accepted
-- on that read (#2891), and a driver edit refuses a state that leaves it none.
CREATE TEMP TABLE lab_catalog_delay_target (name text NOT NULL) ON COMMIT DROP;
INSERT INTO lab_catalog_delay_target (name)
SELECT DISTINCT coalesce(pt.name, mt.name) FROM command_type ct
  LEFT JOIN property_type pt ON pt.id = ct.target_property_type_id
  LEFT JOIN metric_type mt ON mt.id = ct.target_metric_type_id
 WHERE NOT ct.official AND coalesce(pt.name, mt.name) IS NOT NULL
   AND (ct.settle_after_seconds IS NOT NULL
        OR jsonb_path_exists(coalesce(ct.value_map, '{}'::jsonb), '$.*.settle_after_seconds'));
DELETE FROM lab_catalog_delay_target k
 WHERE EXISTS (SELECT 1 FROM driver o
                WHERE o.id NOT IN (SELECT id FROM lab_catalog_row WHERE catalog = 'driver')
                  AND jsonb_path_exists(o.spec,
                        '$.polls[*] ? ((exists(@.records) || exists(@.request.walk)) && !(exists(@.identity))).emits[*] ? (@.name == $k)',
                        jsonb_build_object('k', k.name)));
UPDATE lab_catalog_row r SET kept = true
 WHERE r.catalog = 'driver'
   AND (EXISTS (SELECT 1 FROM endpoint e WHERE e.driver_id = r.id)
        OR EXISTS (SELECT 1 FROM product q WHERE q.driver_id = r.id
                    AND q.id NOT IN (SELECT id FROM lab_catalog_row WHERE catalog = 'product' AND NOT kept))
        OR EXISTS (SELECT 1 FROM driver d JOIN lab_catalog_delay_target k
                     ON jsonb_path_exists(d.spec,
                          '$.polls[*] ? ((exists(@.records) || exists(@.request.walk)) && !(exists(@.identity))).emits[*] ? (@.name == $k)',
                          jsonb_build_object('k', k.name))
                    WHERE d.id = r.id));
INSERT INTO lab_catalog_repoint (from_id, to_id)
SELECT r.id, l.id FROM lab_catalog_row r JOIN driver l ON l.namespace = 'local' AND l.name = r.name
 WHERE r.catalog = 'driver' AND r.kept;
UPDATE endpoint e SET driver_id = m.to_id FROM lab_catalog_repoint m WHERE e.driver_id = m.from_id;
UPDATE product q SET driver_id = m.to_id FROM lab_catalog_repoint m WHERE q.driver_id = m.from_id;
UPDATE lab_catalog_row r SET kept = false FROM lab_catalog_repoint m WHERE m.from_id = r.id;
TRUNCATE lab_catalog_repoint;

-- A vendor is kept when a product that stays names it.
UPDATE lab_catalog_row r SET kept = true
 WHERE r.catalog = 'vendor'
   AND EXISTS (SELECT 1 FROM product q WHERE q.vendor_id = r.id
                AND q.id NOT IN (SELECT id FROM lab_catalog_row WHERE catalog = 'product' AND NOT kept));
INSERT INTO lab_catalog_repoint (from_id, to_id)
SELECT r.id, l.id FROM lab_catalog_row r JOIN vendor l ON l.namespace = 'local' AND l.name = r.name
 WHERE r.catalog = 'vendor' AND r.kept;
UPDATE product q SET vendor_id = m.to_id FROM lab_catalog_repoint m WHERE q.vendor_id = m.from_id;
UPDATE lab_catalog_row r SET kept = false FROM lab_catalog_repoint m WHERE m.from_id = r.id;

-- The rest of the kept rows move to local in place, keeping their uuids.
UPDATE product t SET namespace = 'local', official = false, updated_at = now()
  FROM lab_catalog_row r WHERE r.catalog = 'product' AND r.kept AND r.id = t.id;
UPDATE driver t SET namespace = 'local', official = false, updated_at = now()
  FROM lab_catalog_row r WHERE r.catalog = 'driver' AND r.kept AND r.id = t.id;
UPDATE vendor t SET namespace = 'local', official = false, updated_at = now()
  FROM lab_catalog_row r WHERE r.catalog = 'vendor' AND r.kept AND r.id = t.id;

-- Everything else of the lab's goes: products first, so no product left
-- names a driver or vendor about to go.
DELETE FROM product t USING lab_catalog_row r WHERE r.catalog = 'product' AND NOT r.kept AND r.id = t.id;
DELETE FROM driver t USING lab_catalog_row r WHERE r.catalog = 'driver' AND NOT r.kept AND r.id = t.id;
DELETE FROM vendor t USING lab_catalog_row r WHERE r.catalog = 'vendor' AND NOT r.kept AND r.id = t.id;

-- migrate:down
-- Forward-only: a deleted row is the earlier boot seed's to plant again, and a
-- row moved to local is the operator's now.
SELECT 1;

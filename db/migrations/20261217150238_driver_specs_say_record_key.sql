-- migrate:up

-- A poll or a listener that reads a service's records names how to find each
-- one in a block called record_key (it was called identity; #3633, Epic
-- #3624). This renames the block in every stored driver spec, and nothing
-- else in the spec changes. A spec with no identity block is not touched, so
-- a second run changes nothing.
--
-- The baked tasks an outpost runs (task.spec) are the server's own notes, not
-- driver specs, and keep their word.
UPDATE driver d
   SET spec = d.spec
       || CASE WHEN jsonb_path_exists(d.spec, '$.polls[*].identity') THEN
            jsonb_build_object('polls', (
              SELECT jsonb_agg(CASE WHEN e ? 'identity'
                                    THEN (e - 'identity') || jsonb_build_object('record_key', e -> 'identity')
                                    ELSE e END ORDER BY o)
                FROM jsonb_array_elements(d.spec -> 'polls') WITH ORDINALITY AS t(e, o)))
          ELSE '{}'::jsonb END
       || CASE WHEN jsonb_path_exists(d.spec, '$.listeners[*].identity') THEN
            jsonb_build_object('listeners', (
              SELECT jsonb_agg(CASE WHEN e ? 'identity'
                                    THEN (e - 'identity') || jsonb_build_object('record_key', e -> 'identity')
                                    ELSE e END ORDER BY o)
                FROM jsonb_array_elements(d.spec -> 'listeners') WITH ORDINALITY AS t(e, o)))
          ELSE '{}'::jsonb END
 WHERE jsonb_path_exists(d.spec, '$.polls[*].identity')
    OR jsonb_path_exists(d.spec, '$.listeners[*].identity');

-- migrate:down

UPDATE driver d
   SET spec = d.spec
       || CASE WHEN jsonb_path_exists(d.spec, '$.polls[*].record_key') THEN
            jsonb_build_object('polls', (
              SELECT jsonb_agg(CASE WHEN e ? 'record_key'
                                    THEN (e - 'record_key') || jsonb_build_object('identity', e -> 'record_key')
                                    ELSE e END ORDER BY o)
                FROM jsonb_array_elements(d.spec -> 'polls') WITH ORDINALITY AS t(e, o)))
          ELSE '{}'::jsonb END
       || CASE WHEN jsonb_path_exists(d.spec, '$.listeners[*].record_key') THEN
            jsonb_build_object('listeners', (
              SELECT jsonb_agg(CASE WHEN e ? 'record_key'
                                    THEN (e - 'record_key') || jsonb_build_object('identity', e -> 'record_key')
                                    ELSE e END ORDER BY o)
                FROM jsonb_array_elements(d.spec -> 'listeners') WITH ORDINALITY AS t(e, o)))
          ELSE '{}'::jsonb END
 WHERE jsonb_path_exists(d.spec, '$.polls[*].record_key')
    OR jsonb_path_exists(d.spec, '$.listeners[*].record_key');

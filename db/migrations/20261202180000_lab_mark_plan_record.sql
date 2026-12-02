-- migrate:up
-- The plan a kept lab was seeded with (#2938): the scenario, the size, the
-- scene and a digest of the plan, written on the lab's own mark when its seed
-- lays the fleet down. A later run compares this record, not where the
-- learner left the systems, so a learner's own moves survive a re-run and a
-- lab kept at another size is still caught. All null on a mark written before
-- the record existed (such a lab re-runs as it always did) and on a database
-- that is no lab's.
alter table lab_mark add column if not exists seeded_scenario text;
alter table lab_mark add column if not exists seeded_systems integer;
alter table lab_mark add column if not exists seeded_scene text;
alter table lab_mark add column if not exists seeded_plan_digest text;

-- migrate:down
alter table lab_mark drop column if exists seeded_plan_digest;
alter table lab_mark drop column if exists seeded_scene;
alter table lab_mark drop column if exists seeded_systems;
alter table lab_mark drop column if exists seeded_scenario;

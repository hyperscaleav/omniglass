-- migrate:up
alter table outpost add column if not exists release_version text;

-- migrate:down
alter table outpost drop column if exists release_version;

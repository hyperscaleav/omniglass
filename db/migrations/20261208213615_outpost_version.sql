-- migrate:up
alter table outpost add column if not exists release_version text;
alter table outpost add column if not exists protocol_version integer;

-- migrate:down
alter table outpost drop column if exists protocol_version;
alter table outpost drop column if exists release_version;

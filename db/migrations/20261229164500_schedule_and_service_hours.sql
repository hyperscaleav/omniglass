-- migrate:up
-- A schedule (#4172, slice 5 of #3331) is a named entry in a catalog: a time
-- zone, the hours for each weekday, and dates that differ from the week. It says
-- nothing about what it is for; each use picks one and says what it does with
-- it. Service hours, below, are the first use. Nothing reads the hours yet;
-- KPIs are a later slice. A booking also "schedules" a system (a relationship
-- type); that is a different thing from this catalog.
--
-- The catalog follows the severity level's shape (ADR-0318): a namespace, a
-- name unique install-wide, and an official flag. The built-in "Always" is
-- written by the boot seed, never here.
create table if not exists schedule (
    id uuid primary key default uuidv7(),
    namespace text not null default 'local',
    name text not null constraint schedule_name_key unique,
    label text,
    official boolean not null default false,
    time_zone text not null,
    weekly jsonb not null default '{}'::jsonb,
    dates jsonb not null default '[]'::jsonb,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    constraint schedule_namespace_check check (namespace ~ '^[a-z0-9][a-z0-9-]*$'),
    constraint schedule_builtin_official_check check (namespace <> 'builtin' or official),
    constraint schedule_weekly_check check (jsonb_typeof(weekly) = 'object'),
    constraint schedule_dates_check check (jsonb_typeof(dates) = 'array')
);

-- Service hours: which schedule the platform, a location or a system is in
-- service by, on the cascade's exclusive owner arc. At most one row per owner. A
-- component has none of its own: it follows its primary system, or else its
-- location. The platform always has one (the seed writes it), so the platform
-- tier can be replaced and never removed.
--
-- A schedule in use cannot be deleted (the key has no cascade). A location or a
-- system that is deleted takes its service hours with it.
create table if not exists service_hours (
    id uuid primary key default uuidv7(),
    owner_kind text not null,
    location_id uuid references location(id) on delete cascade,
    system_id uuid references system(id) on delete cascade,
    schedule_id uuid not null references schedule(id),
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    constraint service_hours_owner_kind_check check (owner_kind in ('platform', 'location', 'system')),
    constraint service_hours_owner_arc check (
        (owner_kind = 'platform' and location_id is null and system_id is null)
        or (owner_kind = 'location' and location_id is not null and system_id is null)
        or (owner_kind = 'system' and system_id is not null and location_id is null))
);

create unique index if not exists service_hours_platform_key on service_hours (owner_kind) where owner_kind = 'platform';
create unique index if not exists service_hours_location_key on service_hours (location_id) where location_id is not null;
create unique index if not exists service_hours_system_key on service_hours (system_id) where system_id is not null;
create index if not exists service_hours_schedule_idx on service_hours (schedule_id);

-- migrate:down
drop table if exists service_hours;
drop table if exists schedule;

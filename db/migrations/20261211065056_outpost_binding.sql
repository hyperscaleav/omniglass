-- migrate:up
-- Placement is a cascaded value (#3514): an operator sets the outpost once for
-- the platform, a place or a component, and every endpoint under it uses that
-- outpost unless it says otherwise (its own pin). The binding is its own typed
-- table, owned on the cascade's exclusive arc. There is no system band, as for
-- secrets: a system is a set of parts, and each part is collected where it is.
-- At most one binding per owner. outpost_id is a real key to an outpost, and an
-- empty one means the server collects (the explicit answer, which beats a
-- binding above it).
--
-- Deleting an outpost deletes its bindings (on delete cascade), never turns
-- them into "the server": the endpoints below fall back to whatever resolves
-- above, as if the binding had never been made.
create table if not exists outpost_binding (
    id uuid primary key default uuidv7(),
    owner_kind text not null,
    component_id uuid references component(id) on delete cascade,
    location_id uuid references location(id) on delete cascade,
    outpost_id uuid references outpost(user_id) on delete cascade,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    constraint outpost_binding_owner_kind_check check (owner_kind in ('platform', 'location', 'component')),
    constraint outpost_binding_owner_arc check (
        (owner_kind = 'platform' and component_id is null and location_id is null)
        or (owner_kind = 'location' and location_id is not null and component_id is null)
        or (owner_kind = 'component' and component_id is not null and location_id is null))
);

create unique index if not exists outpost_binding_platform_key on outpost_binding (owner_kind) where owner_kind = 'platform';
create unique index if not exists outpost_binding_location_key on outpost_binding (location_id) where owner_kind = 'location';
create unique index if not exists outpost_binding_component_key on outpost_binding (component_id) where owner_kind = 'component';
create index if not exists outpost_binding_outpost_idx on outpost_binding (outpost_id) where outpost_id is not null;

-- The one resolver (#3514), in three functions, each built on the one before.
-- location_placement_for gives each location the collector its bindings set
-- and where that came from: the deepest location binding at or above it, else
-- the platform binding, else the server. component_placement_for gives each
-- component the same, with its own component bindings (the deepest up its
-- component tree) ahead of its location's answer. endpoint_placement_for is
-- that for each endpoint, with the endpoint's own pin (an outpost, or the
-- server) ahead of every binding. All are worked out on every call from the
-- bindings; nothing is stored on the endpoint, the component or the location.
--
-- Each takes the ids to resolve, or null for every row. The walk goes UP from
-- the ids asked for (one recursive walk for the whole batch, nearest binding
-- first), so one endpoint, or the 200 a batch of tasks names, costs the depth
-- of their trees and not the size of the fleet. The views below are the
-- null-ids calls, for a read that wants the whole fleet (an outpost's
-- worklist, a list); a query that already knows its endpoints calls the
-- function with them. A location read, a component read and every routing
-- query use these same functions.
--
-- outpost_id is the collector: an outpost's id, or null for the server. A push
-- endpoint (a webhook) is never placed; the routing helpers leave it out by its
-- transport, as before. source_kind is pin, component, location, platform or
-- default; the source ids name the component or location the winning binding
-- sits on. The functions use their own alias names (px_...), so a caller's
-- aliases (c, e, i, d) never clash with theirs.
create or replace function location_placement_for(ids uuid[])
returns table (location_id uuid, outpost_id uuid, source_kind text, source_location_id uuid)
language sql stable as $fn$
with recursive
px_start(id) as (
    select px_l.id from location px_l where ids is not null and px_l.id = any(ids)
    union all
    select px_l.id from location px_l where ids is null
),
px_up(start_id, id, parent_id, depth) as (
    select px_s.id, px_l.id, px_l.parent_id, 0 from px_start px_s join location px_l on px_l.id = px_s.id
    union all
    select px_u.start_id, px_p.id, px_p.parent_id, px_u.depth + 1 from px_up px_u join location px_p on px_p.id = px_u.parent_id
) cycle id set px_cyc using px_path,
px_near(start_id, binding_id) as (
    select distinct on (px_u.start_id) px_u.start_id, px_b.id
    from px_up px_u join outpost_binding px_b on px_b.owner_kind = 'location' and px_b.location_id = px_u.id
    order by px_u.start_id, px_u.depth
)
select px_s.id,
       px_w.outpost_id,
       case when px_n.binding_id is not null then 'location'
            when px_pb.id is not null then 'platform'
            else 'default' end,
       px_w.location_id
from px_start px_s
left join px_near px_n on px_n.start_id = px_s.id
left join outpost_binding px_pb on px_pb.owner_kind = 'platform' and px_n.binding_id is null
left join outpost_binding px_w on px_w.id = coalesce(px_n.binding_id, px_pb.id)
$fn$;

create or replace function component_placement_for(ids uuid[])
returns table (component_id uuid, outpost_id uuid, source_kind text, source_component_id uuid, source_location_id uuid)
language sql stable as $fn$
with recursive
px_start(id, parent_id, location_id) as (
    select px_c.id, px_c.parent_id, px_c.location_id from component px_c where ids is not null and px_c.id = any(ids)
    union all
    select px_c.id, px_c.parent_id, px_c.location_id from component px_c where ids is null
),
px_up(start_id, id, parent_id, depth) as (
    select px_s.id, px_s.id, px_s.parent_id, 0 from px_start px_s
    union all
    select px_u.start_id, px_p.id, px_p.parent_id, px_u.depth + 1 from px_up px_u join component px_p on px_p.id = px_u.parent_id
) cycle id set px_cyc using px_path,
px_near(start_id, binding_id) as (
    select distinct on (px_u.start_id) px_u.start_id, px_b.id
    from px_up px_u join outpost_binding px_b on px_b.owner_kind = 'component' and px_b.component_id = px_u.id
    order by px_u.start_id, px_u.depth
),
px_loc as (
    select * from location_placement_for(case when ids is null then null
        else array(select distinct px_s.location_id from px_start px_s where px_s.location_id is not null) end)
)
select px_s.id,
       case when px_n.binding_id is not null then px_w.outpost_id
            when px_lp.location_id is not null then px_lp.outpost_id
            else px_pw.outpost_id end,
       case when px_n.binding_id is not null then 'component'
            when px_lp.location_id is not null then px_lp.source_kind
            when px_pw.id is not null then 'platform'
            else 'default' end,
       case when px_n.binding_id is not null then px_w.component_id end,
       case when px_n.binding_id is not null then null
            when px_lp.location_id is not null then px_lp.source_location_id end
from px_start px_s
left join px_near px_n on px_n.start_id = px_s.id
left join outpost_binding px_w on px_w.id = px_n.binding_id
left join px_loc px_lp on px_lp.location_id = px_s.location_id and px_n.binding_id is null
left join outpost_binding px_pw on px_pw.owner_kind = 'platform' and px_n.binding_id is null and px_lp.location_id is null
$fn$;

create or replace function endpoint_placement_for(ids uuid[])
returns table (endpoint_id uuid, outpost_id uuid, source_kind text, source_component_id uuid, source_location_id uuid)
language sql stable as $fn$
with
px_start as (
    select px_e.id, px_e.component, px_e.pinned_to_server, px_e.outpost_id from endpoint px_e where ids is not null and px_e.id = any(ids)
    union all
    select px_e.id, px_e.component, px_e.pinned_to_server, px_e.outpost_id from endpoint px_e where ids is null
),
px_cp as (
    select * from component_placement_for(case when ids is null then null
        else array(select distinct px_s.component from px_start px_s where px_s.component is not null) end)
)
select px_e.id,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then px_e.outpost_id
            when px_cp.component_id is not null then px_cp.outpost_id else px_pb.outpost_id end,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then 'pin'
            else coalesce(px_cp.source_kind, case when px_pb.id is not null then 'platform' else 'default' end) end,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then null else px_cp.source_component_id end,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then null else px_cp.source_location_id end
from px_start px_e
left join px_cp on px_cp.component_id = px_e.component
left join outpost_binding px_pb on px_pb.owner_kind = 'platform' and px_cp.component_id is null
$fn$;

create or replace view location_placement as select * from location_placement_for(null);
create or replace view component_placement as select * from component_placement_for(null);
create or replace view endpoint_placement as select * from endpoint_placement_for(null);

-- migrate:down
drop view if exists endpoint_placement;
drop view if exists component_placement;
drop view if exists location_placement;
drop function if exists endpoint_placement_for(uuid[]);
drop function if exists component_placement_for(uuid[]);
drop function if exists location_placement_for(uuid[]);
drop table if exists outpost_binding;

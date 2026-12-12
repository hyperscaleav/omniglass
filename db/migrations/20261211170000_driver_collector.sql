-- migrate:up
-- A driver can say its endpoints are collected by the server (#3555). The spec
-- carries the choice ("collector": "server"); a generated column reads it, so
-- the placement function finds it with an index and not by parsing every spec.
-- The order becomes: the endpoint's pin, then the driver's declaration, then
-- the component, place and platform settings, then the server. The new source
-- is 'driver'.
alter table driver add column if not exists collector text generated always as (spec->>'collector') stored;
create index if not exists driver_collects_on_server on driver (id) where collector = 'server';

-- Same function as 20261211150000_placement_fast_path.sql, with the driver
-- step added. Its fast paths stay: with no component or place binding and no
-- driver that declares the server, it answers from the pin and the platform
-- binding alone, as before. With such a driver it takes the general path, whose
-- check of an endpoint's driver is skipped unless one exists.
create or replace function endpoint_placement_for(ids uuid[])
returns table (endpoint_id uuid, outpost_id uuid, source_kind text, source_component_id uuid, source_location_id uuid)
language plpgsql stable rows 100 set plan_cache_mode = force_generic_plan as $fn$
#variable_conflict use_column
declare
    px_driver boolean;
    px_bound boolean;
begin
    -- One statement answers both gate questions, so the fast path pays for one
    -- probe and not two.
    select exists (select 1 from outpost_binding px_x where px_x.owner_kind in ('component', 'location')),
           exists (select 1 from driver px_dd where px_dd.collector = 'server')
      into px_bound, px_driver;
    if not px_driver and not px_bound then
        if ids is null then
            return query
            select px_e.id,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then px_e.outpost_id else px_pb.outpost_id end,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then 'pin'
                        when px_pb.id is not null then 'platform' else 'default' end,
                   null::uuid, null::uuid
            from endpoint px_e
            left join outpost_binding px_pb on px_pb.owner_kind = 'platform';
        else
            return query
            select px_e.id,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then px_e.outpost_id else px_pb.outpost_id end,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then 'pin'
                        when px_pb.id is not null then 'platform' else 'default' end,
                   null::uuid, null::uuid
            from endpoint px_e
            left join outpost_binding px_pb on px_pb.owner_kind = 'platform'
            where px_e.id = any(ids);
        end if;
        return;
    end if;
    return query
    with
    px_start as (
        select px_e.id, px_e.component, px_e.pinned_to_server, px_e.outpost_id,
               (px_driver and px_e.driver_id is not null
                and exists (select 1 from driver px_d where px_d.id = px_e.driver_id and px_d.collector = 'server')) as srv
        from endpoint px_e where ids is not null and px_e.id = any(ids)
        union all
        select px_e.id, px_e.component, px_e.pinned_to_server, px_e.outpost_id,
               (px_driver and px_e.driver_id is not null
                and exists (select 1 from driver px_d where px_d.id = px_e.driver_id and px_d.collector = 'server'))
        from endpoint px_e where ids is null
    ),
    px_cp as (
        select * from component_placement_for(case when ids is null then null
            else array(select distinct px_s.component from px_start px_s
                       where px_s.component is not null and not px_s.pinned_to_server and px_s.outpost_id is null and not px_s.srv) end)
    )
    select px_e.id,
           case when px_e.pinned_to_server or px_e.outpost_id is not null then px_e.outpost_id
                when px_e.srv then null::uuid
                when px_cp.component_id is not null then px_cp.outpost_id else px_pb.outpost_id end,
           case when px_e.pinned_to_server or px_e.outpost_id is not null then 'pin'
                when px_e.srv then 'driver'
                else coalesce(px_cp.source_kind, case when px_pb.id is not null then 'platform' else 'default' end) end,
           case when px_e.pinned_to_server or px_e.outpost_id is not null or px_e.srv then null else px_cp.source_component_id end,
           case when px_e.pinned_to_server or px_e.outpost_id is not null or px_e.srv then null else px_cp.source_location_id end
    from px_start px_e
    left join px_cp on px_cp.component_id = px_e.component
    left join outpost_binding px_pb on px_pb.owner_kind = 'platform' and px_cp.component_id is null;
end
$fn$;

-- migrate:down
-- The function as #3553 wrote it, which does not read the column, then the
-- column goes.
create or replace function endpoint_placement_for(ids uuid[])
returns table (endpoint_id uuid, outpost_id uuid, source_kind text, source_component_id uuid, source_location_id uuid)
language plpgsql stable rows 100 set plan_cache_mode = force_generic_plan as $fn$
#variable_conflict use_column
begin
    if not exists (select 1 from outpost_binding px_x where px_x.owner_kind in ('component', 'location')) then
        if ids is null then
            return query
            select px_e.id,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then px_e.outpost_id else px_pb.outpost_id end,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then 'pin'
                        when px_pb.id is not null then 'platform' else 'default' end,
                   null::uuid, null::uuid
            from endpoint px_e
            left join outpost_binding px_pb on px_pb.owner_kind = 'platform';
        else
            return query
            select px_e.id,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then px_e.outpost_id else px_pb.outpost_id end,
                   case when px_e.pinned_to_server or px_e.outpost_id is not null then 'pin'
                        when px_pb.id is not null then 'platform' else 'default' end,
                   null::uuid, null::uuid
            from endpoint px_e
            left join outpost_binding px_pb on px_pb.owner_kind = 'platform'
            where px_e.id = any(ids);
        end if;
        return;
    end if;
    return query
    with
    px_start as (
        select px_e.id, px_e.component, px_e.pinned_to_server, px_e.outpost_id from endpoint px_e where ids is not null and px_e.id = any(ids)
        union all
        select px_e.id, px_e.component, px_e.pinned_to_server, px_e.outpost_id from endpoint px_e where ids is null
    ),
    px_cp as (
        select * from component_placement_for(case when ids is null then null
            else array(select distinct px_s.component from px_start px_s where px_s.component is not null and not px_s.pinned_to_server and px_s.outpost_id is null) end)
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
    left join outpost_binding px_pb on px_pb.owner_kind = 'platform' and px_cp.component_id is null;
end
$fn$;

drop index if exists driver_collects_on_server;
alter table driver drop column if exists collector;

-- migrate:up
-- Placement got a fixed cost on every read (#3514): three nested SQL functions,
-- each planned afresh on every call, each walking up a tree even when no
-- binding sits on that tree. This keeps the same answers and does less work
-- (#3553):
--
-- * Each function is plpgsql, so its two statements are planned once per
--   connection and not on every call.
-- * It checks first which kinds of binding exist. With none that can matter
--   (no component or place binding for an endpoint or component, no place
--   binding for a place), it answers from the pin and the platform binding
--   alone, and the nested functions are never called. An install that never
--   binds pays little more than a plain read of the endpoint.
-- * A component with no parent has nothing to walk: its own binding, if any, is
--   found by a direct match, and only components with a parent start a walk.
-- * The walk up a tree is bounded by depth instead of tracking each path. The
--   trees cannot loop (a move that would make a loop is refused), and the bound
--   makes a loop harmless anyway: the nearest binding still wins.
--
-- The functions keep their names, arguments and columns, so the views and every
-- caller stay as they are.
create or replace function location_placement_for(ids uuid[])
returns table (location_id uuid, outpost_id uuid, source_kind text, source_location_id uuid)
language plpgsql stable rows 100 set plan_cache_mode = force_generic_plan as $fn$
#variable_conflict use_column
begin
    if not exists (select 1 from outpost_binding px_x where px_x.owner_kind = 'location') then
        if ids is null then
            return query
            select px_l.id, px_pb.outpost_id, case when px_pb.id is not null then 'platform' else 'default' end, null::uuid
            from location px_l left join outpost_binding px_pb on px_pb.owner_kind = 'platform';
        else
            return query
            select px_l.id, px_pb.outpost_id, case when px_pb.id is not null then 'platform' else 'default' end, null::uuid
            from location px_l left join outpost_binding px_pb on px_pb.owner_kind = 'platform'
            where px_l.id = any(ids);
        end if;
        return;
    end if;
    return query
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
        where px_u.depth < 64
    ),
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
    left join outpost_binding px_w on px_w.id = coalesce(px_n.binding_id, px_pb.id);
end
$fn$;

create or replace function component_placement_for(ids uuid[])
returns table (component_id uuid, outpost_id uuid, source_kind text, source_component_id uuid, source_location_id uuid)
language plpgsql stable rows 100 set plan_cache_mode = force_generic_plan as $fn$
#variable_conflict use_column
begin
    if not exists (select 1 from outpost_binding px_x where px_x.owner_kind in ('component', 'location')) then
        if ids is null then
            return query
            select px_c.id, px_pw.outpost_id, case when px_pw.id is not null then 'platform' else 'default' end, null::uuid, null::uuid
            from component px_c left join outpost_binding px_pw on px_pw.owner_kind = 'platform';
        else
            return query
            select px_c.id, px_pw.outpost_id, case when px_pw.id is not null then 'platform' else 'default' end, null::uuid, null::uuid
            from component px_c left join outpost_binding px_pw on px_pw.owner_kind = 'platform'
            where px_c.id = any(ids);
        end if;
        return;
    end if;
    return query
    with recursive
    px_start(id, parent_id, location_id) as (
        select px_c.id, px_c.parent_id, px_c.location_id from component px_c where ids is not null and px_c.id = any(ids)
        union all
        select px_c.id, px_c.parent_id, px_c.location_id from component px_c where ids is null
    ),
    px_up(start_id, id, parent_id, depth) as (
        select px_s.id, px_s.id, px_s.parent_id, 0 from px_start px_s
        where px_s.parent_id is not null and exists (select 1 from outpost_binding px_x where px_x.owner_kind = 'component')
        union all
        select px_u.start_id, px_p.id, px_p.parent_id, px_u.depth + 1 from px_up px_u join component px_p on px_p.id = px_u.parent_id
        where px_u.depth < 64
    ),
    px_near(start_id, binding_id) as (
        select distinct on (px_c.start_id) px_c.start_id, px_b.id
        from (select px_u.start_id, px_u.id, px_u.depth from px_up px_u
              union all
              select px_s.id, px_s.id, 0 from px_start px_s where px_s.parent_id is null) px_c
        join outpost_binding px_b on px_b.owner_kind = 'component' and px_b.component_id = px_c.id
        order by px_c.start_id, px_c.depth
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
    left join outpost_binding px_pw on px_pw.owner_kind = 'platform' and px_n.binding_id is null and px_lp.location_id is null;
end
$fn$;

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

-- migrate:down
-- The functions as #3514 made them are in 20261211065056_outpost_binding.sql;
-- its down drops them. Nothing to undo here that a later down needs.
select 1;

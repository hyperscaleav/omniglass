import { api } from "../api/client";
import type { ComponentGlanceBody, GlanceKeyBody, IdentityValueBody, SystemGlanceBody } from "../api/api.gen";
import type { EffectiveProperty } from "./owner_properties";
import type { EffectiveMetric } from "./component_metrics";
import type { ComponentKeyInstances } from "./component_instances";
import { query } from "@solidjs/router";
import { liveRead } from "./live";

// At a glance (#3069) is one view read per owner: the server picks the values
// whose producing driver stars their key, from each value's provenance, so the
// console reads neither the endpoint list nor the driver catalog to know them.

export type StarredKey = { key: string; lane: GlanceKeyBody["lane"] };

// Glance is one owner's starred keys, in order, and the rows holding them.
export type Glance = {
  keys: GlanceKeyBody[];
  properties: EffectiveProperty[];
  metrics: EffectiveMetric[];
  instances: ComponentKeyInstances[];
};

// A component's glance also says which component it is (#4039): the values its
// drivers list as identity, in order, for the first lines of its page.
export type ComponentGlance = Glance & { identity: IdentityValueBody[] };

export type MemberGlance = Glance & { id: string; component: string };

export type SystemGlance = Glance & { members: MemberGlance[] };

const glanceOf = (b: Omit<ComponentGlanceBody, "component" | "identity">): Glance => ({
  keys: b.keys ?? [],
  properties: (b.properties ?? []) as EffectiveProperty[],
  metrics: (b.metrics ?? []) as EffectiveMetric[],
  instances: (b.instances ?? []) as ComponentKeyInstances[],
});

export async function componentGlance(component: string): Promise<ComponentGlance> {
  const res = await api.GET("/views/components/{name}/glance", { params: { path: { name: component } } });
  if (res.error) throw res.error;
  const b = res.data as ComponentGlanceBody;
  return { ...glanceOf(b), identity: b.identity ?? [] };
}

export const componentGlanceQuery = query(componentGlance, "glance/component");

export async function systemGlance(system: string): Promise<SystemGlance> {
  const res = await api.GET("/views/systems/{name}/glance", { params: { path: { name: system } } });
  if (res.error) throw res.error;
  const b = res.data as SystemGlanceBody;
  return { ...glanceOf(b), members: (b.members ?? []).map((m) => ({ ...glanceOf(m), id: m.id, component: m.component })) };
}

// The system page's glance: fresh over the tab's stream on the system's topic
// (a member's health recompute notices the system too), never a topic per member.
export const systemGlanceLive = liveRead("glance/system", (system: string) => systemGlance(system), (system) => [`system:${system}`], undefined, { observed: true });

// starredOf is a glance's keys as the Timeline's lanes take them.
export const starredOf = (g: Glance | undefined): StarredKey[] => (g?.keys ?? []).map((k) => ({ key: k.key, lane: k.lane }));

// glanceIntervals is each starred key's poll interval in ms, the cadence a
// value is judged stale against; a key no scheduled poll emits has none.
export function glanceIntervals(g: Glance): Map<string, number> {
  return new Map(g.keys.filter((k) => k.every_seconds > 0).map((k) => [k.key, k.every_seconds * 1000]));
}

// orderMembers is a system's member glances in the Components section's
// order (the ids of the members filling a slot, in that order), leaving out a
// member that fills none: it is not the system's to headline (#3163).
export function orderMembers(members: readonly MemberGlance[], order: readonly string[]): MemberGlance[] {
  const byId = new Map(members.map((m) => [m.id, m]));
  return order.flatMap((id) => byId.get(id) ?? []);
}

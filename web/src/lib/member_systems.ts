import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { MemberSystemBody } from "../api/api.gen";
import { keyPrefix } from "./read";

// The systems in a system (#4569). One that fills no slot is only listed here:
// it keeps its own settings and never affects the outer system's health.

export type MemberSystem = MemberSystemBody;

export async function memberSystems(name: string): Promise<MemberSystem[]> {
  const { data, error } = await api.GET("/systems/{name}/member-systems", { params: { path: { name } } });
  if (error) throw error;
  return data?.members ?? [];
}

export const memberSystemsQuery = query(memberSystems, "member-systems");
export const memberSystemsKeys = (name: string): string[] => [keyPrefix(memberSystemsQuery, name)];

export async function addMemberSystem(system: string, member: string): Promise<void> {
  const { error } = await api.PUT("/systems/{name}/member-systems/{member}", { params: { path: { name: system, member } } });
  if (error) throw error;
}

export async function removeMemberSystem(system: string, member: string): Promise<void> {
  const { error } = await api.DELETE("/systems/{name}/member-systems/{member}", { params: { path: { name: system, member } } });
  if (error) throw error;
}

// A system inside another, at any depth: by its parent, or as a member.
export type InnerSystem = { id?: string; name: string; label?: string; movable: boolean };

type Held = { id: string; name: string; label?: string; parent_id?: string | null; actions?: string[] };

// innerSystems walks both relations down from one system, each system once.
// One the reader may not open is named and cannot be moved from here.
export async function innerSystems(system: string, systems: Held[]): Promise<InnerSystem[]> {
  const out: InnerSystem[] = [];
  const seen = new Set([system]);
  const add = (id: string, s: InnerSystem) => {
    if (seen.has(id || s.name)) return;
    seen.add(id || s.name);
    out.push(s);
  };
  const walk = [system];
  for (let i = 0; i < walk.length; i++) {
    const at = walk[i];
    for (const s of systems.filter((x) => x.parent_id === at)) add(s.id, { id: s.id, name: s.name, label: s.label, movable: !!s.actions?.includes("update") });
    for (const m of await memberSystems(at)) {
      const held = systems.find((x) => x.id === m.id);
      add(m.id ?? "", { id: m.id || undefined, name: m.name, label: m.label, movable: !!held?.actions?.includes("update") });
    }
    for (const s of out) if (s.id && !walk.includes(s.id)) walk.push(s.id);
  }
  return out;
}

export const innerSystemsQuery = query(innerSystems, "inner-systems");

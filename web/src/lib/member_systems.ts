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

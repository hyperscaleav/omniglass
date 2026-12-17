import { api } from "../api/client";
import type { CreateRelationshipInputBody, ListComponentRelationshipsOutputBody, UnmatchedRecordBody, UnmatchedRecordsOutputBody } from "../api/api.gen";
import { can, type Me } from "./auth";
import { entityLabel } from "./entities";
import type { Component } from "./components";
import type { System } from "./systems";
import type { Relationship } from "./relationships";
import { query } from "@solidjs/router";

// The records a service reports, and where each one lands (#1389, #3633): thin
// typed wrappers over the generated client.
//
// A SERVICE is a component that reports on other things (a meeting platform, a
// controller in front of many devices). Each thing it reports on is a RECORD,
// named by a key (a registered property type) and a value (the service's own id
// for it). An OBSERVATION RELATIONSHIP says which system or component a record
// is about, and the record's values land there. A record with no relationship
// is UNMATCHED: its values land nowhere until one is made. Making or ending a
// relationship writes onto both ends, so it takes update on both.

export type { Relationship };
export type ComponentRelationships = ListComponentRelationshipsOutputBody;
export type UnmatchedRecord = UnmatchedRecordBody;
export type UnmatchedRecords = UnmatchedRecordsOutputBody;
export type DownstreamKind = CreateRelationshipInputBody["downstream_kind"];

export const componentRelationshipsQuery = query(listComponentRelationships, "component-relationships");
export const unmatchedRecordsQuery = query(listUnmatchedRecords, "unmatched-records");

// listComponentRelationships asks for observations only: the hidden counts then
// count records the reader cannot see, not components the service manages.
export async function listComponentRelationships(component: string): Promise<ComponentRelationships> {
  const { data, error } = await api.GET("/components/{name}/relationships", {
    params: { path: { name: component }, query: { type: "observation" } },
  });
  if (error) throw error;
  return data as ComponentRelationships;
}

export async function listUnmatchedRecords(component: string): Promise<UnmatchedRecords> {
  const { data, error } = await api.GET("/components/{name}/unmatched", { params: { path: { name: component } } });
  if (error) throw error;
  return data as UnmatchedRecords;
}

// observedRecords is the records this component observes, out of everything it
// is joined to: the list also holds the relationships that point at it.
export const observedRecords = (r: ComponentRelationships | undefined, componentId: string): Relationship[] =>
  (r?.relationships ?? []).filter((x) => x.type === "observation" && x.upstream_id === componentId);

// observe makes the relationship from one record to what it is about, each end
// addressed by its uuid so two that share a name never collide (ADR-0062).
export async function observe(component: string, key: string, value: string, downstreamKind: DownstreamKind, downstream: string): Promise<Relationship> {
  const { data, error } = await api.POST("/relationships", {
    body: { type: "observation", upstream: component, key, value, downstream_kind: downstreamKind, downstream },
  });
  if (error) throw error;
  return data as Relationship;
}

export async function endRelationship(id: string): Promise<void> {
  const { error } = await api.DELETE("/relationships/{id}", { params: { path: { id } } });
  if (error) throw error;
}

// recordRowKey is a row's stable handle across polls: a key and a value
// joined by a character neither carries in practice, so the rows keep their
// open picker and focus when a fresh read lands.
export const recordRowKey = (key: string, value: string) => `${key}\u0000${value}`;

// mayUpdateDownstream is whether the caller may write onto one system or
// component: the kind's update permission, and the row's own actions
// (scope-aware) when the row carries them.
export const mayUpdateDownstream = (me: Me | null | undefined, kind: DownstreamKind, actions?: string[]) =>
  can(me, kind, "update") && (Array.isArray(actions) ? actions.includes("update") : true);

// downstreamChoices is what the picker offers: the systems and components the
// caller may update, never the service itself (its own values already land on
// it), each kind sorted by what it reads as. The server has the last word; this
// only keeps the picker from offering one it would refuse.
export function downstreamChoices(systems: System[], components: Component[], serviceId: string, me: Me | null | undefined) {
  const may = (kind: DownstreamKind, actions?: string[]) => mayUpdateDownstream(me, kind, actions);
  const byLabel = (a: { name: string; label?: string }, b: { name: string; label?: string }) => entityLabel(a).localeCompare(entityLabel(b));
  return {
    systems: systems.filter((s) => may("system", s.actions)).sort(byLabel),
    components: components.filter((c) => c.id !== serviceId && may("component", c.actions)).sort(byLabel),
  };
}

// refusalWords says why the server refused to make or end a relationship, in
// plain words first and its own reason after: a 403 is a permission one end
// lacks (the server names which), a 404 an end that is gone or outside the
// caller's read (said without naming more, as the server does), a 422 a
// relationship the rules refuse.
export function refusalWords(e: unknown): string {
  const o = e as { status?: number; detail?: string; title?: string } | null | undefined;
  const why = o?.detail ?? o?.title ?? "The operation failed.";
  switch (o?.status) {
    case 403:
      return `Not allowed: ${why}`;
    case 404:
      return "Not found: it is gone, or outside what you can see.";
    case 422:
      return `Not a valid relationship: ${why}`;
    default:
      return why;
  }
}

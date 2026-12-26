import { api } from "../api/client";
import type { CreateRelationshipInputBody, RecordMatchBody, RecordValueBody, UnmatchedRecordBody, UnmatchedRecordsOutputBody } from "../api/api.gen";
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
// controller in front of many components). Each thing it reports on is a RECORD,
// named by a key (a registered property type) and a value (the service's own id
// for it). A RELATIONSHIP says which system or component a record is about,
// and the record's values land there: manages (commands can go back through
// the service too) or schedules (a booking service's system). A record with no
// relationship is UNMATCHED: its values are kept, and shown nowhere, until one is made. Making
// one takes edit and command rights on both components, or update on both ends
// when it leads to a system, and update on either end ends it (#3889). Only
// someone who may update the service sees its unmatched records.

export type { Relationship };
export type UnmatchedRecord = UnmatchedRecordBody;
export type RecordValue = RecordValueBody;
export type UnmatchedRecords = UnmatchedRecordsOutputBody;
export type RecordMatch = RecordMatchBody;
export type DownstreamKind = CreateRelationshipInputBody["downstream_kind"];

export const unmatchedRecordsQuery = query(listUnmatchedRecords, "unmatched-records");

export async function listUnmatchedRecords(component: string): Promise<UnmatchedRecords> {
  const { data, error } = await api.GET("/components/{name}/unmatched", { params: { path: { name: component } } });
  if (error) throw error;
  return data as UnmatchedRecords;
}

// relate makes the relationship from one unmatched record to what it is
// about, of the type the record says matches it, each end addressed by its
// uuid so two that share a name never collide (ADR-0062).
export async function relate(component: string, record: UnmatchedRecord, downstreamKind: DownstreamKind, downstream: string): Promise<Relationship> {
  const { data, error } = await api.POST("/relationships", {
    body: { type: record.relationship_type, upstream: component, key: record.key, value: record.value, downstream_kind: downstreamKind, downstream },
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

// mayUpdateEnd is whether the caller may write onto one system or
// component: the kind's update permission, and the row's own actions
// (scope-aware) when the row carries them.
export const mayUpdateEnd = (me: Me | null | undefined, kind: DownstreamKind, actions?: string[]) =>
  can(me, kind, "update") && (Array.isArray(actions) ? actions.includes("update") : true);

// mayLink is whether the caller may link a record of a service to one system or
// component (#3889), by what the server says on each row: update on both ends for a
// system, and link on both for a component, which is update and command:issue where
// each of them reaches.
export function mayLink(me: Me | null | undefined, service: { actions?: string[] } | undefined, kind: DownstreamKind, actions?: string[]): boolean {
  if (kind === "system") return mayUpdateEnd(me, "component", service?.actions) && mayUpdateEnd(me, "system", actions);
  return !!service?.actions?.includes("link") && !!actions?.includes("link");
}

// downstreamChoices is what the picker offers: the systems and components the
// caller may link to, never the service itself (its own values already land on
// it), each kind sorted by what it reads as.
export function downstreamChoices(systems: System[], components: Component[], serviceId: string, me: Me | null | undefined) {
  const byLabel = (a: { name: string; label?: string }, b: { name: string; label?: string }) => entityLabel(a).localeCompare(entityLabel(b));
  const service = components.find((c) => c.id === serviceId);
  return {
    systems: systems.filter((s) => mayLink(me, service, "system", s.actions)).sort(byLabel),
    components: components.filter((c) => c.id !== serviceId && mayLink(me, service, "component", c.actions)).sort(byLabel),
  };
}

// refusalWords says why the server refused to make or end a relationship, in
// plain words first and its own reason after: a 403 is a permission the caller
// lacks (the server says which), a 404 an end that is gone or outside the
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

// whatItIs is what a service says an unmatched thing is, as lines: its make
// and model together, then each other property with its label.
export function whatItIs(u: UnmatchedRecord): string[] {
  const says = u.says ?? [];
  const make = says.filter((s) => s.key === "manufacturer" || s.key === "model-number").map((s) => s.value).join(" ");
  const rest = says.filter((s) => s.key !== "manufacturer" && s.key !== "model-number").map((s) => `${s.label} ${s.value}`);
  return make ? [make, ...rest] : rest;
}

// listed joins words as a list: "a", "a and b", "a, b and c".
const listed = (words: string[]) => (words.length < 2 ? words.join("") : `${words.slice(0, -1).join(", ")} and ${words.at(-1)}`);

// matchOutcome is what came of the driver's match for a record, in a few words, empty
// for one with nothing to say. The service's other records on the same thing are some by
// name, then how many more there are and how many the reader cannot see.
export function matchOutcome(m: RecordMatch): string {
  const names = m.also_on ?? [];
  const more = m.also_on_count - m.also_on_hidden - names.length;
  switch (m.outcome) {
    case "none":
      return "no match";
    case "no_field":
      return "not reported";
    case "several":
      return "more than one match";
    case "shared":
      return `also on ${listed([...names, ...(more > 0 ? [`${more} more`] : []), ...(m.also_on_hidden > 0 ? [`${m.also_on_hidden} you cannot see`] : [])]) || "another record"}`;
    case "disagrees":
      return "two values";
    case "loop":
      return "manages this service";
    case "unlinked":
      return "link ended by a person";
    default:
      return "";
  }
}

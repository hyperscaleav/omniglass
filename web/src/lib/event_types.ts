import { api } from "../api/client";
import type { CatalogNameRef } from "./catalog_key";
import { query } from "@solidjs/router";

// The Event Types catalog data layer: thin typed wrappers over the /event-types
// surface, the twin of the Properties catalog. An event type is a registered
// occurrence key (a single kebab name) that an occurrence is typed by. Official
// event types are seed-owned and read-only; custom ones are operator-created.
// payload_schema is an optional JSON Schema fragment for the occurrence payload.

export type EventTypeRow = {
  // The namespace the row lives in (ADR-0318): builtin shipped, local the operator's.
  namespace: string;
  name: string;
  label?: string;
  description?: string;
  payload_schema?: unknown;
  official: boolean;
};

export const eventTypesQuery = query(listEventTypes, "event_types");

export async function listEventTypes(): Promise<EventTypeRow[]> {
  const { data, error } = await api.GET("/event-types");
  if (error) throw error;
  return (data?.event_types ?? []) as EventTypeRow[];
}

export type CreateEventType = {
  name: string;
  label?: string;
  description?: string;
  payload_schema?: unknown;
};

export async function createEventType(body: CreateEventType): Promise<EventTypeRow> {
  const { data, error } = await api.POST("/event-types", { body });
  if (error) throw error;
  return data as EventTypeRow;
}

export type UpdateEventType = {
  label?: string;
  description?: string;
  payload_schema?: unknown;
};

export async function updateEventType(ref: CatalogNameRef, body: UpdateEventType): Promise<void> {
  const { error } = await api.PATCH("/event-types/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
}

export async function deleteEventType(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/event-types/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

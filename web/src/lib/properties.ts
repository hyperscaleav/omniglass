import { api } from "../api/client";
import type { CatalogNameRef } from "./catalog_key";
import { query } from "@solidjs/router";

// The Properties catalog data layer: thin typed wrappers over the /property-types
// surface. A property is a canonical, typed, non-numeric signal named by a key
// that a sample observes and a field declares; numeric signals live on the metric
// lane (/metric-types, lib/metric_types, the Metrics page). Official properties
// are seed-owned and read-only; custom properties are operator created.
// validation is a JSON Schema fragment.

export type PropertyDataType = "string" | "bool" | "json";

export const PROPERTY_DATA_TYPES: PropertyDataType[] = ["string", "bool", "json"];

export type PropertyRow = {
  // The row's uuid, the stable form of name: a contract line binds it.
  id?: string;
  // The namespace the row lives in (ADR-0318): builtin shipped, local the operator's.
  namespace: string;
  name: string;
  data_type: string;
  label?: string;
  description?: string;
  validation?: unknown;
  official: boolean;
  // The calc rule that writes this key, when one does (#1019).
  written_by?: { rule: string; rule_id: string };
  // Who may write this key (ADR-0161): collected, outpost-probe, platform, calc.
  // Names the writer for a key no calc rule writes.
  writer_class?: string;
};

export const propertiesQuery = query(listProperties, "properties");

export async function listProperties(): Promise<PropertyRow[]> {
  const { data, error } = await api.GET("/property-types");
  if (error) throw error;
  return (data?.properties ?? []) as PropertyRow[];
}

export type CreateProperty = {
  name: string;
  data_type: PropertyDataType;
  label?: string;
  description?: string;
  validation?: unknown;
};

export async function createProperty(body: CreateProperty): Promise<PropertyRow> {
  const { data, error } = await api.POST("/property-types", { body });
  if (error) throw error;
  return data as PropertyRow;
}

export type UpdateProperty = {
  label?: string;
  description?: string;
  validation?: unknown;
};

export async function updateProperty(ref: CatalogNameRef, body: UpdateProperty): Promise<void> {
  const { error } = await api.PATCH("/property-types/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
}

export async function deleteProperty(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/property-types/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

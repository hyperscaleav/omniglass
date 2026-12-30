import { api } from "../api/client";
import type { CatalogIdRef, CatalogNameRef } from "./catalog_key";
import type { ClassifierKind, PatchContractLine } from "./classifier_properties";
import { query } from "@solidjs/router";

// The classifier-metrics data layer: the metric lane of lib/classifier_properties,
// thin typed wrappers over the generated client for the declared-METRIC contract
// of the same three classifiers. A contract line names a catalog metric every
// owner of the classifier carries, with an optional numeric default and a
// required flag:
//
//   product       declares for a component
//   standard      declares for a system
//   location type declares for a location
//
// An owner resolves each declared metric to its series' latest sample, or to the
// default here until one arrives; a metric's values are telemetry, so there is
// no per-owner "set" the way a property has.
//
// A line is addressed by (classifier id, metric name), so the write is a PUT and
// is idempotent: declaring a metric the classifier already declares revises the
// line in place. Official (seed-owned) classifiers are read-only, refused
// server-side.

export type ClassifierMetric = {
  metric_type_name: string;
  metric_type_id: string;
  // The contract default, a number shaped by the metric's data_type; omitted
  // when the contract sets none.
  default_value?: unknown;
  required: boolean;
};

export type SetClassifierMetric = {
  // Omit for no default; the value is validated server-side against the metric's
  // data_type, so the caller coerces the text input before sending it.
  default_value?: unknown;
  required: boolean;
};

// The kind is the first argument, so two classifiers that share an id never
// collide, and the classifier is keyed by its namespace and key (ADR-0318), so a
// shipped classifier and the operator's of the same name never share an entry.
export const classifierMetricsQuery = query((kind: ClassifierKind, namespace: string, id: string) => classifierMetrics(kind, { namespace, id }), "classifier-metrics");

export async function classifierMetrics(kind: ClassifierKind, parent: CatalogIdRef): Promise<ClassifierMetric[]> {
  const res =
    kind === "standard"
      ? await api.GET("/standards/{namespace}/{id}/metrics", { params: { path: { namespace: parent.namespace, id: parent.id } } })
      : kind === "location-type"
        ? await api.GET("/location-types/{namespace}/{id}/metrics", { params: { path: { namespace: parent.namespace, id: parent.id } } })
        : await api.GET("/products/{namespace}/{id}/metrics", { params: { path: { namespace: parent.namespace, id: parent.id } } });
  if (res.error) throw res.error;
  return (res.data?.metrics ?? []) as ClassifierMetric[];
}

export async function setClassifierMetric(
  kind: ClassifierKind,
  parent: CatalogIdRef,
  metric: CatalogNameRef,
  body: SetClassifierMetric,
): Promise<ClassifierMetric> {
  const path = { namespace: parent.namespace, id: parent.id, metric_namespace: metric.namespace, metric: metric.name };
  const res =
    kind === "standard"
      ? await api.PUT("/standards/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path }, body })
      : kind === "location-type"
        ? await api.PUT("/location-types/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path }, body })
        : await api.PUT("/products/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path }, body });
  if (res.error) throw res.error;
  return res.data as ClassifierMetric;
}

// patchClassifierMetric changes part of a declared line and leaves the rest as it
// is; a line withdrawn meanwhile is refused, never declared again (#4208).
export async function patchClassifierMetric(
  kind: ClassifierKind,
  parent: CatalogIdRef,
  metric: CatalogNameRef,
  body: PatchContractLine,
): Promise<ClassifierMetric> {
  const path = { namespace: parent.namespace, id: parent.id, metric_namespace: metric.namespace, metric: metric.name };
  const res =
    kind === "standard"
      ? await api.PATCH("/standards/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path }, body })
      : kind === "location-type"
        ? await api.PATCH("/location-types/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path }, body })
        : await api.PATCH("/products/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path }, body });
  if (res.error) throw res.error;
  return res.data as ClassifierMetric;
}

// deleteClassifierMetric withdraws one line from the contract. Owners keep any
// samples their series already hold, now off-contract.
export async function deleteClassifierMetric(kind: ClassifierKind, parent: CatalogIdRef, metric: CatalogNameRef): Promise<void> {
  const path = { namespace: parent.namespace, id: parent.id, metric_namespace: metric.namespace, metric: metric.name };
  const res =
    kind === "standard"
      ? await api.DELETE("/standards/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path } })
      : kind === "location-type"
        ? await api.DELETE("/location-types/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path } })
        : await api.DELETE("/products/{namespace}/{id}/metrics/{metric_namespace}/{metric}", { params: { path } });
  if (res.error) throw res.error;
}

// The metric mirror of component_properties: the effective read the component's
// Telemetry list consumes (#786, #3093). Same route grammar, same resolution story
// (contract default until a sample arrives, is_sampled marks the live
// series); the server does the resolving, this file only fetches.
import { api } from "../api/client";
import type { EffectiveMetricBody } from "../api/api.gen";
import { query } from "@solidjs/router";

export type EffectiveMetric = EffectiveMetricBody;

export async function effectiveMetrics(component: string): Promise<EffectiveMetric[]> {
  const res = await api.GET("/components/{name}/metrics", { params: { path: { name: component } } });
  if (res.error) throw res.error;
  return (res.data?.metrics ?? []) as EffectiveMetric[];
}

export const effectiveMetricsQuery = query(effectiveMetrics, "component-metrics");

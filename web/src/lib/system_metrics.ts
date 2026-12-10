// The system mirror of component_metrics: the effective read the zoom's KPI
// tiles consume (#790). The standard's contract resolved to the latest
// sample or the declared default; the server does the resolving.
import { api } from "../api/client";
import type { EffectiveMetricBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { liveRead } from "./live";
import { keyPrefix } from "./read";

export type EffectiveMetric = EffectiveMetricBody;

export async function systemMetrics(system: string): Promise<EffectiveMetric[]> {
  const res = await api.GET("/systems/{name}/metrics", { params: { path: { name: system } } });
  if (res.error) throw res.error;
  return (res.data?.metrics ?? []) as EffectiveMetric[];
}

export const systemMetricsQuery = query(systemMetrics, "system-metrics");
// The system tab's read: fresh over the tab's stream on the system's topic.
// systemMetricsKeys is every read of one system's metrics, for revalidate.
export const systemMetricsKeys = (system: string): string[] => [keyPrefix(systemMetricsQuery, system), keyPrefix(systemMetricsLive, system)];
export const systemMetricsLive = liveRead("system-metrics/live", (system: string) => systemMetrics(system), (system) => [`system:${system}`]);

// The system-scoped activity reads (#793): the events and log lines behind
// the workspace's Events and Logs tabs. One call each for the room's whole
// story, rows labeled by owner; the server merges and caps.
import { api } from "../api/client";
import type { SystemEventBody, SystemLogBody } from "../api/api.gen";
import { logQuery, type LogFilter, type LogSeverity } from "./logs";
import type { TimeRange } from "./time_range";
import { eventQuery, type EventFilter } from "./events";
import { query } from "@solidjs/router";


export type SystemEvent = SystemEventBody;
export type SystemLog = SystemLogBody;

// SystemLogs is the members' lines under the filter, with the sources the
// window carries whatever the filter (#1145).
export type SystemLogs = { logs: SystemLog[]; sources: string[] };

export async function systemEvents(system: string, f: EventFilter = {}): Promise<SystemEvent[]> {
  const res = await api.GET("/systems/{name}/events", { params: { path: { name: system }, query: eventQuery(f) } });
  if (res.error) throw res.error;
  return (res.data?.events ?? []) as SystemEvent[];
}

export async function systemLogs(system: string, f: LogFilter = {}): Promise<SystemLogs> {
  const res = await api.GET("/systems/{name}/logs", { params: { path: { name: system }, query: logQuery(f) } });
  if (res.error) throw res.error;
  return { logs: (res.data?.logs ?? []) as SystemLog[], sources: res.data?.sources ?? [] };
}

export const systemEventsQuery = query((system: string, key: string, source: string, q: string, range?: TimeRange) => systemEvents(system, { key, source, q, range }), "system-events");
export const systemLogsQuery = query((system: string, severity: LogSeverity | "", source: string, q: string, range?: TimeRange) => systemLogs(system, { severity, source, q, range }), "system-logs");

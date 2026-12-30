// What a widget test stands on: /views:run and the metric and property
// catalogs answered from a fake, and a hub whose stream the test writes the server's events to.
import { vi } from "vitest";
import { ViewHub, type ViewBinding, type ViewResult } from "../lib/binding";
import { FakeStream } from "./view_stream";
import { uuidFor } from "../lib/testids";
import { marked } from "./server";

export const T0 = Date.parse("2026-01-01T10:00:00Z");
export const at = (seconds: number) => new Date(T0 + seconds * 1000).toISOString();

export const AMP = uuidFor("amp");
export const DISPLAY = uuidFor("display");

export const binding: ViewBinding = { primitive: "metric", kind: "component", refs: ["amp", "display"], keys: ["temp"], window_seconds: 600 };

export const result = (over: Partial<ViewResult> = {}): ViewResult => ({
  cursor: "boot.1",
  covered_from: at(-3600),
  from: at(-600),
  to: at(0),
  entities: [
    { id: AMP, name: "amp", kind: "component" },
    { id: DISPLAY, name: "display", kind: "component" },
  ],
  metric: [
    { entity: AMP, key: "temp", instance: "", points: [{ ts: at(-300), value: 40 }, { ts: at(-10), value: 41 }] },
    { entity: DISPLAY, key: "temp", instance: "", points: [{ ts: at(-300), value: 60 }, { ts: at(-10), value: 85 }] },
  ],
  ...over,
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(marked(status < 500 ? body : { $schema: "http://localhost/api/v1/schemas/ErrorModel.json", ...(body as object) })), { status, headers: { "content-type": status < 400 ? "application/json" : "application/problem+json" } });

// routes answers the other reads a widget makes; undefined passes on.
export function widgetServer(answer: () => ViewResult | { status: number; detail: string }, routes?: (url: string) => unknown) {
  const runs: unknown[] = [];
  const opened: FakeStream[] = [];
  vi.stubGlobal("fetch", async (req: Request) => {
    const own = routes?.(req.url);
    if (own !== undefined) return json(own);
    if (req.url.includes("/metric-types")) return json({ metric_types: [{ name: "temp", label: "Temperature", unit: "C", namespace: "builtin", data_type: "float", official: true }] });
    if (req.url.includes("/property-types")) return json({ properties: [{ name: "input", label: "Input", namespace: "builtin", data_type: "string", validation: { enum: ["hdmi1", "usbc"] }, official: true }] });
    runs.push(await req.json());
    const a = answer();
    if ("status" in a) return json({ status: a.status, detail: a.detail }, a.status);
    return json({ cursor: a.cursor, now: a.now ?? a.to, results: [a] });
  });
  const hub = new ViewHub({
    open: (path, signal) => {
      const s = new FakeStream(path, signal);
      opened.push(s);
      return Promise.resolve(s.response);
    },
    settleMs: 0,
  });
  const send = (entity: string, value: number, seconds: number) =>
    opened.at(-1)!.send("rows", { cursor: "boot.2", bindings: [{ binding: 0, metric: [{ entity, key: "temp", instance: "", ts: at(seconds), value }] }] });
  // One rows event for the first binding, whatever its primitive.
  const push = (rows: Record<string, unknown>) => opened.at(-1)!.send("rows", { cursor: "boot.2", bindings: [{ binding: 0, ...rows }] });
  return { hub, runs, opened, send, push };
}

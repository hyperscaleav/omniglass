import { api } from "../api/client";
import type { RunSample } from "../api/api.gen";
import { can, type Me } from "./auth";
import type { Driver } from "./drivers";
import type { MetricRow } from "./metric_types";

// The poll test's data layer (#2427): run one of an endpoint's polls now through
// the outpost that holds it (POST /endpoints/{endpoint}/polls/{poll}:run) and
// read what came back. Pure helpers below keep the component a drawing of them.

// A sample as the run wire carries it, the generated shape (its instance a
// table row's, #2889).
export type PollSample = RunSample;

export type PollRun = {
  endpoint: string;
  component?: string;
  outpost: string;
  poll: string;
  samples: PollSample[] | null;
  faults?: string[] | null;
  took_ms: number;
};

// runEndpointPoll runs the poll now and lands its samples as a scheduled run's
// do. A refusal is thrown as the problem the server answered (status, detail).
export async function runEndpointPoll(endpoint: string, poll: string): Promise<PollRun> {
  const { data, error } = await api.POST("/endpoints/{endpoint}/polls/{poll}:run", { params: { path: { endpoint, poll }, query: {} } });
  if (error) throw error;
  return data as PollRun;
}

// The body a test of a device not saved yet takes (#3871): what the add-a-component
// form holds. location is a uuid or a name; outpost pins the collector.
export type ComponentTestBody = {
  location?: string;
  product?: string;
  driver: string;
  outpost?: string;
  inputs: Record<string, string>;
  polls?: string[];
};

// testNewComponent runs a driver's poll against a device before anything is
// saved (POST /components:test), through the outpost the new endpoint would
// take, and answers as a run now does. Nothing is stored. A refusal is thrown
// as the problem the server answered.
export async function testNewComponent(body: ComponentTestBody, poll: string): Promise<PollRun> {
  const { data, error } = await api.POST("/components:test", { body: { ...body, polls: [poll] } });
  if (error) throw error;
  const r = data?.results?.[0];
  return { endpoint: "", outpost: data?.outpost ?? "", poll: r?.poll ?? poll, samples: r?.samples ?? [], faults: r?.faults ?? [], took_ms: r?.took_ms ?? 0 };
}

// testPollRefusal is why the caller may not run a poll, or null when it may. A
// hint for the control only (can() is not scope-aware): the server is the authority.
export function testPollRefusal(me: Me | null | undefined): string | null {
  return can(me, "endpoint", "run") ? null : "Testing a poll needs the endpoint:run permission.";
}

// pollNames are the polls a driver's spec declares: the names the run route takes.
export function pollNames(driver: Driver | undefined): string[] {
  return (driver?.spec?.polls ?? []).map((p) => p.name);
}

export type PollFailureKind = "gated" | "no-outpost" | "timeout" | "busy" | "failed";
export type PollFailure = { kind: PollFailureKind; title: string; reason: string };

// classifyPollFailure sorts a refusal into what the operator does next. The
// server words the reason (a gate names its cause and how it reopens), so it is
// carried through as written rather than re-derived.
export function classifyPollFailure(e: unknown): PollFailure {
  const o = e as { status?: number; detail?: string; title?: string } | null | undefined;
  const reason = o?.detail ?? o?.title ?? (e instanceof Error ? e.message : "The poll could not be run.");
  switch (o?.status) {
    case 503:
      return { kind: "no-outpost", title: "The outpost is not connected", reason };
    case 409:
      if (/placed on no outpost/.test(reason)) return { kind: "no-outpost", title: "Nothing collects this endpoint", reason };
      // The title says nothing was sent; the reason keeps the gate's own words.
      if (/^the endpoint is (held|gated), so the poll was not sent: /.test(reason))
        return { kind: "gated", title: "The endpoint is gated, so nothing was sent", reason: reason.replace(/^the endpoint is (held|gated), so the poll was not sent: /, "") };
      // A test before saving (#3871) is held by the outpost's gate on the device's host.
      if (/^the outpost held the preview, so nothing was sent: /.test(reason))
        return { kind: "gated", title: "The outpost held the test, so nothing was sent", reason: reason.replace(/^the outpost held the preview, so nothing was sent: /, "") };
      return { kind: "failed", title: "The poll was not run", reason };
    case 504:
      return { kind: "timeout", title: "The outpost did not answer in time", reason };
    case 429:
      return { kind: "busy", title: "Too many runs in flight", reason };
    case 403:
      return { kind: "failed", title: "Not allowed", reason };
    case 422:
      return { kind: "failed", title: "The test could not run", reason };
    default:
      return { kind: "failed", title: "The poll failed", reason };
  }
}

// silentDevice (#3542) is the failure a run carries when the outpost answered
// 200 but the device never did: no samples, and a fault that says the connect
// or the wait failed. The device did not answer, so the test failed. A run
// with no samples and only parse faults did answer, and stays a read. A parse
// fault names the emit or record key it missed (the driver interpreter words
// it so) or the $. path it looked for, and either may itself read like a
// network word, so a fault that names one is never a no-answer. A transport
// fault names a host and port, never a $. path.
const NO_ANSWER = /time(d)? ?out|connection refused|no route to host|network is unreachable|host is unreachable|connect:|dial /i;
const PARSE_FAULT = /\b(emit|record_key) "|\$\./;
export function silentDevice(run: PollRun): PollFailure | null {
  if ((run.samples ?? []).length > 0) return null;
  const fault = (run.faults ?? []).find((f) => !PARSE_FAULT.test(f) && NO_ANSWER.test(f));
  return fault ? { kind: "timeout", title: "The device did not answer", reason: fault } : null;
}

// awaitsProbe is whether a failure is the endpoint's own probe having read it
// down: the gate reopens on the probe's next up verdict (the server words it so),
// so it is a state that passes, unlike a refused credential, which holds until
// someone fixes it.
export function awaitsProbe(f: PollFailure): boolean {
  return f.kind === "gated" && /\bunreachable since\b/.test(f.reason);
}

export type SampleRead = { name: string; text: string; unit?: string; lane?: string; labels?: Record<string, string> };

// readSample is one sample as an operator reads it: a metric's number at its
// type's precision with its unit, a property's text, an event's message. A
// table row's sample is named as its emit is written, its instance in
// brackets (outlet-state[3]), so the rows of one read tell apart.
export function readSample(s: PollSample, metric: MetricRow | undefined): SampleRead {
  const base = { name: s.instance ? `${s.name}[${s.instance}]` : s.name, lane: s.lane, labels: s.labels };
  if (s.value !== undefined && s.value !== null) {
    const text = metric?.precision !== undefined && metric.precision !== null ? s.value.toFixed(metric.precision) : String(s.value);
    return { ...base, text, unit: metric?.unit || undefined };
  }
  return { ...base, text: s.text ?? "" };
}

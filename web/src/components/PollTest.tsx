import { For, Show, createMemo, createTrackedEffect, onCleanup } from "solid-js";
import { createStore } from "solid-js";
import { useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { Zap } from "./icons";
import { useMe } from "../lib/auth";
import { endpointsQuery } from "../lib/endpoints";
import { driversQuery } from "../lib/drivers";
import { metricTypesQuery, type MetricRow } from "../lib/metric_types";
import { awaitsProbe, classifyPollFailure, pollNames, silentDevice, readSample, runEndpointPoll, testPollRefusal, type PollFailure, type PollRun } from "../lib/poll_test";

// PollTest (#2427): the operator's proof that collection works. One button per
// poll the endpoint's driver declares, and Test all, run the poll now through
// the outpost that holds the endpoint and draw what came back in place: each
// sample read with its value and unit and the round trip, or the refusal
// with its real cause. Offered only to a caller holding endpoint:run, and only
// for an endpoint with a driver that has polls (a bare probe has none to run).
//
// Takes the endpoint's id and reads the rest off the shared caches, so a page
// mounts it with one line. Or, for a device not saved yet (#3871), takes a
// preview: the driver whose polls it offers and how to run one, with nothing
// stored. The card, its buttons and its results are the same either way.

type Result =
  | { state: "pending" }
  | { state: "ok"; run: PollRun }
  | { state: PollFailure["kind"]; failure: PollFailure };

// A host that walks the operator through a test (the add-a-component flow,
// #2460) asks for autoRun, which runs every poll once as soon as the endpoint
// and its driver are read, and onResult, which hears each poll settle so it
// can say which step a failure is fixed on.
export type PollOutcome = { ok: true; run: PollRun } | { ok: false; failure: PollFailure };

// A host that tests an endpoint it has only just created (the add-a-component
// flow, #3144) asks for retryUnreachable: a run refused because the endpoint's
// own probe read it down is run again every `every` ms for `within` ms, since
// the probe reopens the gate on its next up verdict, and only then does the
// refusal stand as the answer. Any other refusal stands at once.
export type RetryUnreachable = { within: number; every: number };

// A preview is a test of a device that is not saved yet (#3871): the driver
// whose polls are offered, how one is run, and whether the caller may.
export type PollPreview = { driver: string; run: (poll: string) => Promise<PollRun>; allowed: boolean };

export default function PollTest(props: {
  endpoint?: string;
  preview?: PollPreview;
  autoRun?: boolean;
  retryUnreachable?: RetryUnreachable;
  onResult?: (poll: string, outcome: PollOutcome) => void;
}) {
  const me = useMe();
  const permitted = () => (props.preview ? props.preview.allowed : testPollRefusal(me.data) === null);
  const endpoints = useRead(endpointsQuery, () => permitted() && !props.preview && ([] as const));
  const drivers = useRead(driversQuery, () => permitted() && ([] as const));
  const metrics = useRead(metricTypesQuery, () => permitted() && ([] as const));
  const ep = createMemo(() => endpoints.data?.find((e) => e.id === props.endpoint));
  const driverName = () => props.preview?.driver ?? ep()?.driver;
  const polls = createMemo(() => pollNames(drivers.data?.find((d) => d.name === driverName())));
  const [results, setResults] = createStore<Record<string, Result | undefined>>({});
  const busy = () => polls().some((p) => results[p]?.state === "pending");

  // A retry waiting on the probe stops with the card: a host that took the endpoint back out is not asked again.
  let alive = true;
  onCleanup(() => (alive = false));

  async function test(poll: string) {
    if (!alive) return;
    // An endpoint nothing collects is known from its row: nothing to send. One the
    // server collects is run like any other.
    if (!props.preview && ep()?.collected_by === "none") {
      const reason = ep()?.collection_note || "Server collection is off and no outpost holds this endpoint.";
      setResults((r) => { r[poll] = { state: "no-outpost", failure: { kind: "no-outpost", title: "Nothing collects this endpoint", reason } }; });
      return;
    }
    setResults((r) => { r[poll] = { state: "pending" }; });
    const patience = props.retryUnreachable;
    const until = patience ? Date.now() + patience.within : 0;
    for (;;) {
      try {
        const run = props.preview ? await props.preview.run(poll) : await runEndpointPoll(props.endpoint ?? "", poll);
        if (!alive) return;
        const silent = silentDevice(run);
        if (silent) {
          setResults((r) => { r[poll] = { state: silent.kind, failure: silent }; });
          props.onResult?.(poll, { ok: false, failure: silent });
          return;
        }
        setResults((r) => { r[poll] = { state: "ok", run }; });
        props.onResult?.(poll, { ok: true, run });
        return;
      } catch (e) {
        if (!alive) return;
        const failure = classifyPollFailure(e);
        if (patience && alive && awaitsProbe(failure) && Date.now() < until) {
          await new Promise((r) => setTimeout(r, patience.every));
          if (!alive) return;
          continue;
        }
        setResults((r) => { r[poll] = { state: failure.kind, failure }; });
        props.onResult?.(poll, { ok: false, failure });
        return;
      }
    }
  }

  // The outpost holds one lane per endpoint and a run waits for it, so the
  // polls go in turn rather than beside each other.
  async function testAll() {
    for (const p of polls()) {
      if (!alive) return;
      await test(p);
    }
  }

  let ran = false;
  createTrackedEffect(() => {
    if (!props.autoRun || ran || (!props.preview && !ep()) || polls().length === 0) return;
    ran = true;
    void testAll();
  });

  return (
    <Show when={permitted() && polls().length > 0}>
      <section data-testid="poll-test" class="flex flex-col gap-2">
        <div class="flex flex-wrap items-center gap-2">
          <Eyebrow
            label="Test"
            hint={
              props.preview
                ? "Runs a poll now, through the outpost that would collect this device, and shows what it read. Nothing is saved: not the component, not its endpoint, not what it read."
                : "Runs a poll now, through the outpost that holds this endpoint, and shows what it read. The samples land as a scheduled run's do; the schedule is unchanged. A gated endpoint refuses the run and names why."
            }
          />
          <For each={polls()}>
            {(p) => (
              <Button size="xs" intent="quiet" icon={Zap} label={`Test ${p}`} loading={results[p]?.state === "pending"} disabled={busy()} onClick={() => void test(p)}>
                {p}
              </Button>
            )}
          </For>
          <Show when={polls().length > 1}>
            <Button size="xs" intent="action" icon={Zap} loading={busy()} disabled={busy()} onClick={() => void testAll()}>
              Test all
            </Button>
          </Show>
        </div>
        <For each={polls()}>
          {(p) => (
            <Show when={results[p]}>
              {(r) => <ResultCard poll={p} result={r()} metrics={metrics.data ?? []} />}
            </Show>
          )}
        </For>
      </section>
    </Show>
  );
}

function ResultCard(props: { poll: string; result: Result; metrics: MetricRow[] }) {
  const r = () => props.result;
  return (
    <div data-testid="poll-result" data-poll={props.poll} data-state={r().state} class="rounded-box border border-base-300 bg-base-200/40 text-[12px]">
      {(() => {
        const res = r();
        if (res.state === "pending") {
          return (
            <div class="flex items-center gap-2 px-3 py-2 text-muted">
              <span class="loading loading-spinner loading-xs" />
              <span class="font-data">{props.poll}</span>
              <span>running on the outpost</span>
            </div>
          );
        }
        if (res.state === "ok") return <Read run={res.run} metrics={props.metrics} />;
        return (
          <div role="alert" class="flex flex-col gap-0.5 px-3 py-2">
            <span class="flex items-center gap-2">
              <span class="inline-block size-2 shrink-0 rounded-full bg-error" />
              <span class="font-data">{props.poll}</span>
              <span class="font-medium">{res.failure.title}</span>
            </span>
            <span class="break-words pl-4 text-base-content/70 [overflow-wrap:anywhere]">{res.failure.reason}</span>
          </div>
        );
      })()}
    </div>
  );
}

function Read(props: { run: PollRun; metrics: MetricRow[] }) {
  const samples = () => props.run.samples ?? [];
  const faults = () => props.run.faults ?? [];
  const metricOf = (name: string) => props.metrics.find((m) => m.name === name);
  return (
    <div class="flex flex-col">
      <div class="flex flex-wrap items-center gap-x-2 px-3 py-2">
        <span class={`inline-block size-2 shrink-0 rounded-full ${samples().length ? "bg-success" : "bg-warning"}`} />
        <span class="font-data">{props.run.poll}</span>
        <span class="font-medium">
          {samples().length ? `read ${samples().length} sample${samples().length === 1 ? "" : "s"}` : "answered, but read no samples"}
        </span>
        <span class="text-faint">
          in {props.run.took_ms} ms · via <span class="font-data">{props.run.outpost}</span>
        </span>
      </div>
      <Show when={samples().length}>
        <dl class="grid grid-cols-[minmax(0,auto)_1fr] gap-x-4 gap-y-0.5 border-t border-base-300 px-3 py-2">
          <For each={samples()}>
            {(s) => {
              const read = () => readSample(s, metricOf(s.name));
              return (
                <>
                  <dt class="font-data text-muted">{read().name}</dt>
                  <dd class="font-data">
                    {read().text}
                    <Show when={read().unit}>
                      {" "}
                      <span class="text-faint">{read().unit}</span>
                    </Show>
                    <Show when={read().lane}>
                      {" "}
                      <span class="badge badge-ghost badge-xs">{read().lane}</span>
                    </Show>
                  </dd>
                </>
              );
            }}
          </For>
        </dl>
      </Show>
      <Show when={faults().length}>
        <ul class="border-t border-base-300 px-3 py-2 text-warning">
          <For each={faults()}>{(f) => <li class="font-data">{f}</li>}</For>
        </ul>
      </Show>
    </div>
  );
}

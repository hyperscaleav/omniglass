import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
import Page from "../components/Page";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import KVStacked from "../components/KVStacked";
import FieldRow from "../components/FieldRow";
import Drawer from "../components/Drawer";
import Button from "../components/Button";
import Collapsible from "../components/ui/Collapsible";
import SegmentedControl from "../components/ui/SegmentedControl";
import Tooltip from "../components/ui/Tooltip";
import { Plus, Sliders, Trash } from "../components/icons";
import { PLATFORM_HEALTH_NAME } from "../lib/nav";
import { useFormActions } from "../lib/formactions";
import { systemTypesQuery } from "../lib/system_types";
import { entityLabel } from "../lib/entities";
import { fmtCount } from "../lib/format";
import {
  BASIS_OPTIONS,
  capacityQuery,
  SCALE_TEXT,
  BASIS_TEXT,
  barWidth,
  capacityRefusal,
  costHostsText,
  diskNote,
  diskWhen,
  fmtBytes,
  fmtCores,
  fmtMs,
  fmtRate,
  gapText,
  isKindRow,
  keepUpText,
  limitTip,
  missingGroups,
  NOT_USED_TEXT,
  notMeasuredName,
  notSplitText,
  pct,
  phaseName,
  pipelineMissingName,
  planText,
  queueName,
  queueTip,
  retryCapacity,
  sizeCapacity,
  targetText,
  toneOf,
  whatIfBody,
  whatIfErrors,
  whatIfProblems,
  type Basis,
  type Capacity,
  type CapacityQueue,
  type Tone,
  type TypeRow,
  type WhatIfKey,
} from "../lib/capacity";

// estimatedName turns an estimated figure's key ("server_cpu:target",
// "speed_ratio") into plain words.
function estimatedName(key: string): string {
  if (key === "speed_ratio") return "This host's speed (the bench's times used as they are)";
  const [q, what] = key.split(":");
  if (what === "target") return `${queueName(q)} target (a fallback)`;
  return queueName(q);
}

// Capacity (#3281): how much load Omniglass carries and how much more it takes.
// Each queue is a worker pool, drawn as its actual utilization beside the
// utilization the model forecasts from the deployment's volumes, the headroom
// left, and what to do about it. Every figure is the server's; the page computes
// nothing. The what-if sizes volumes you name through the same route and reads
// back in the same layout, so changing a plan teaches the queues it loads.

const FILL: Record<Tone, string> = { ok: "bg-primary", near: "bg-warning", full: "bg-error" };

export default function PlatformCapacity() {
  const view = useRead(capacityQuery, undefined, { retry: retryCapacity });
  const [whatIf, setWhatIf] = createSignal(false);
  const status = () => (view.error as { status?: number } | null)?.status;
  return (
    <Page
      route="/platform/capacity"
      kind={{ key: "platform", label: PLATFORM_HEALTH_NAME, href: "/platform" }}
    >
      <Show when={view.error}>
        <div role="alert" class={["alert alert-soft text-sm", { "alert-warning": status() === 403, "alert-error": status() !== 403 }]}>
          {capacityRefusal(view.error)}
        </div>
      </Show>
      <Show when={view.data} fallback={<Show when={!view.error}><div class="text-sm text-faint">Loading capacity…</div></Show>}>
        {(c) => <CapacityView body={c()} onWhatIf={() => setWhatIf(true)} />}
      </Show>
      <Drawer open={whatIf()} onClose={() => setWhatIf(false)} title="What if" wide>
        <WhatIfForm close={() => setWhatIf(false)} />
      </Drawer>
    </Page>
  );
}

// CapacityView is the one layout: the live read and the what-if result both
// render through it. The what-if has no actuals, so it carries no ceiling.
function CapacityView(props: { body: Capacity; whatIf?: boolean; onWhatIf?: () => void }) {
  const b = () => props.body;
  return (
    <div class="flex flex-col gap-4" data-testid={props.whatIf ? "whatif-result" : "capacity"}>
      <Show when={props.whatIf}>
        <p class="text-sm text-muted" data-testid="whatif-basis">Sized {b().basis_label}.</p>
      </Show>
      <Show when={b().beyond_measured && b().measured_up_to}>
        {(up) => (
          <div role="note" class="alert alert-warning alert-soft text-sm" data-testid="beyond-measured">
            This fleet is larger than the {fmtCount(up())} systems the bench has measured, so its figures are extrapolated past anything measured.
          </div>
        )}
      </Show>
      <Show when={(b().falling_behind ?? []).length > 0}>
        <div role="alert" class="alert alert-error alert-soft text-sm" data-testid="falling-behind">
          {(b().falling_behind ?? []).map(queueName).join(", ")} {(b().falling_behind ?? []).length === 1 ? "is" : "are"} falling behind now: the backlog grew over the last five minutes. That is past 100% on this machine, whatever the forecast says.
        </div>
      </Show>
      <div class="grid grid-cols-[repeat(auto-fit,minmax(220px,1fr))] gap-4">
        <Show when={!props.whatIf}>
          <Ceiling body={b()} />
        </Show>
        <Evaluations body={b()} />
        <SystemsPerServer body={b()} />
      </div>
      <Pipeline body={b()} />
      <Show when={(b().queues ?? []).length > 0}>
        <Card testid="queues" label="Queues" action={props.onWhatIf && <Button icon={Sliders} size="sm" onClick={props.onWhatIf}>What if</Button>} hint="100% is the most a queue can keep up with: past it, its backlog grows without end. Its target is where its work starts to land late: the busiest the bench ran it while it still met its deadline.">
          <ul class="flex flex-col divide-y divide-base-300">
            <For each={b().queues ?? []} keyed={(q) => q.queue}>{(q) => <QueueRow queue={q()} />}</For>
          </ul>
        </Card>
      </Show>
      <Show when={(b().roles ?? []).length > 0}>
        <Roles body={b()} />
      </Show>
      <NameList testid="not-measured" label="Not measured yet" hint="Queues the platform does not report utilization for yet." items={b().not_measured} name={notMeasuredName} />
      <NameList testid="not-forecast" label="Not forecast yet" hint="Driver tasks that have not been polled, so their samples per poll are unknown and none is guessed." items={b().not_forecast_yet} />
      <NameList testid="estimated" label="Estimated" hint="Figures that still lean on an estimate: a queue not yet priced from a clean unit, a target that is a fallback, or this host's speed not read. They are shown, not hidden." items={b().estimated} name={estimatedName} />
      <Show when={b().host_facts}>
        {(h) => (
          <p class="text-xs text-faint" data-testid="host-facts">
            Read against {fmtCount(h().server_cores)} server cores, {fmtCount(h().database_cores)} database cores, and one core {h().speed_from ? `${h().speed_ratio.toFixed(2)} times the bench's time` : "taken as fast as the bench's (not read)"}.
          </p>
        )}
      </Show>
      <NotCalibrated keys={b().not_yet_calibrated} />
    </div>
  );
}

function Card(props: { testid: string; label: string; hint?: string; action?: JSX.Element; children: JSX.Element }) {
  return (
    <section class="card border border-base-300 bg-base-200" data-testid={props.testid}>
      <div class="card-body gap-3 p-5">
        <Show when={props.action} fallback={<Eyebrow label={props.label} hint={props.hint} />}>
          <div class="flex items-center justify-between gap-2">
            <Eyebrow label={props.label} hint={props.hint} />
            {props.action}
          </div>
        </Show>
        {props.children}
      </div>
    </section>
  );
}

function Fact(props: { label: string; hint: string; children: JSX.Element; sub?: string; testid?: string }) {
  return (
    <div class="card min-w-0 border border-base-300 bg-base-200" data-testid={props.testid}>
      <div class="card-body min-w-0 gap-1 p-5">
        <KVStacked label={props.label} hint={props.hint} value={<span class="block text-2xl font-semibold leading-none">{props.children}</span>} />
        <Show when={props.sub}>
          <div class="text-xs text-faint" data-testid={props.testid ? `${props.testid}-sub` : undefined}>{props.sub}</div>
        </Show>
      </div>
    </div>
  );
}

function Ceiling(props: { body: Capacity }) {
  const c = () => props.body.ceiling;
  const sub = () => {
    if (!c().withheld) return `per second at the ${queueName(c().bottleneck).toLowerCase()} limit`;
    const m = c().message;
    return m && !/not enough load/i.test(m) ? m : undefined;
  };
  return (
    <Fact
      testid="ceiling"
      label="Ceiling"
      hint="The arrival rate that saturates the busiest queue, read from its live utilization."
      sub={sub()}
    >
      <Show
        when={!c().withheld && c().rate_per_second !== undefined}
        fallback={
          <span class="text-base" data-testid="ceiling-state">
            <span class="block">Not enough load to estimate</span>
            <Show when={c().reference_per_second !== undefined}>
              <span class="mt-1 block text-sm font-normal text-muted" data-testid="ceiling-reference">
                <span class="font-data tnum">{fmtRate(c().reference_per_second!)}</span> per second, {c().reference_label ?? "calibrated reference"}
              </span>
            </Show>
          </span>
        }
      >
        <span class="font-data tnum" data-testid="ceiling-rate">{fmtRate(c().rate_per_second!)}</span>
      </Show>
    </Fact>
  );
}

function Evaluations(props: { body: Capacity }) {
  const b = () => props.body;
  return (
    <Fact
      testid="evaluations"
      label="Evaluations per second"
      hint="The rule evaluations the forecast counts. A rule whose inputs did not change is skipped, so this is far fewer than the samples that land."
      sub={b().evaluations_per_second > 0 ? b().evaluations_per_second_label || undefined : undefined}
    >
      <Show when={b().evaluations_per_second > 0} fallback={<span class="text-faint" data-testid="evaluations-none">-</span>}>
        <span class="font-data tnum">{fmtRate(b().evaluations_per_second)}</span>
      </Show>
    </Fact>
  );
}

// How many systems one server holds; a quiet state (the server cannot say)
// takes no space.
function SystemsPerServer(props: { body: Capacity }) {
  const atLeast = () => props.body.systems_per_server_at_least;
  return (
    <Show when={props.body.systems_per_server}>
      {(n) => (
        <Fact
          testid="systems-per-server"
          label="Systems per server"
          hint="How many systems one server holds before one of its queues reaches its target, where its work starts to land late. It never claims more than the largest fleet the bench has measured."
          sub={atLeast() ? "the largest fleet the bench has measured" : "before a queue reaches its target"}
        >
          <Show when={atLeast()}>
            <span class="text-base font-normal">At least </span>
          </Show>
          <span class="font-data tnum">{fmtCount(n())}</span>
        </Fact>
      )}
    </Show>
  );
}

// The evaluation pipeline's formula (#3391): its parts for this fleet, or,
// until the bench has measured them, its workers, its target and what it
// still lacks. With no worker count the server cannot say, and it takes no
// space.
function Pipeline(props: { body: Capacity }) {
  const p = () => props.body.pipeline;
  const missing = () => (p()?.missing ?? []).map(pipelineMissingName);
  return (
    <Show when={p() && p().workers > 0}>
      <Card
        testid="pipeline"
        label="Evaluation pipeline"
        hint="How many systems the rule evaluation pipeline holds. Each worker has 1000 ms a second and is sized to use a target share of it. The passes take a fixed time whatever the fleet; what is left, over what one system costs, is the systems it holds."
      >
        <p class="font-data text-sm" data-testid="pipeline-formula">{p().formula}</p>
        <table class="table table-sm">
          <tbody>
            <tr data-testid="pipeline-workers">
              <th class="font-normal text-muted">Workers (W)</th>
              <td class="font-data tnum whitespace-nowrap">{fmtCount(p().workers)}</td>
              <td class="text-xs text-faint">goroutines that run the rules at once</td>
            </tr>
            <tr data-testid="pipeline-target">
              <th class="font-normal text-muted">Target (u)</th>
              <td class="font-data tnum whitespace-nowrap">{pct(p().target)}</td>
              <td class="text-xs text-faint">{p().target_measured ? "of each worker's second, the busiest the bench ran it on time" : "of each worker's second, a hand-picked fallback"}</td>
            </tr>
            <Show when={p().complete && p().cost_per_system_ms !== undefined}>
              <tr data-testid="pipeline-cost">
                <th class="font-normal text-muted">Cost per system (c)</th>
                <td class="font-data tnum whitespace-nowrap">{fmtMs(p().cost_per_system_ms!)}</td>
                <td class="text-xs text-faint">a second: its evaluations, more for each that opens or clears a mark</td>
              </tr>
              <tr data-testid="pipeline-fixed">
                <th class="font-normal text-muted">Fixed cost (F)</th>
                <td class="font-data tnum whitespace-nowrap">{fmtMs(p().fixed_ms!)}</td>
                <td class="text-xs text-faint">a second, whatever the fleet</td>
              </tr>
              <tr data-testid="pipeline-not-split">
                <th class="font-normal text-muted">Does not split</th>
                <td class="font-data tnum whitespace-nowrap">{fmtMs(p().fixed_not_split_ms!)}</td>
                <td class="text-xs text-faint">a second of {notSplitText(p().not_split)}: every worker pays it</td>
              </tr>
              <tr data-testid="pipeline-systems">
                <th class="font-normal text-muted">Holds</th>
                <td class="font-data tnum whitespace-nowrap">{fmtCount(p().systems ?? 0)}</td>
                <td class="text-xs text-faint">systems at the target</td>
              </tr>
            </Show>
          </tbody>
        </table>
        <Show when={!p().complete && missing().length > 0}>
          <p class="text-sm text-muted" data-testid="pipeline-missing">
            Not measured yet: {missing().join("; ")}. Until it is, the pipeline is sized by the most the bench saw it complete.
          </p>
        </Show>
        <Show when={p().complete && (p().phases ?? []).length > 0}>
          <p class="text-xs text-faint" data-testid="pipeline-phases">
            {(p().phases ?? []).map((ph) => `${phaseName(ph.phase)} ${fmtMs(ph.fixed_ms)} fixed, ${fmtMs(ph.per_system_ms)} a system`).join("; ")}.
          </p>
        </Show>
      </Card>
    </Show>
  );
}

function QueueRow(props: { queue: CapacityQueue }) {
  const q = () => props.queue;
  const kind = () => isKindRow(q());
  return (
    <li class="grid grid-cols-1 items-center gap-x-4 gap-y-2 py-3 md:grid-cols-[minmax(0,12rem)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,9rem)]" data-testid="queue" data-queue={q().queue} data-bottleneck={q().bottleneck ? "true" : undefined}>
      <div class={["flex min-w-0 items-center gap-1.5", { "pl-4": kind() }]}>
        <span class={["truncate text-sm font-medium", { "font-normal text-muted": kind() }]}>{queueName(q().queue)}</span>
        <InfoTip text={q().counted_in ? queueTip(q().queue) : [queueTip(q().queue), limitTip(q())].filter(Boolean).join(" ")} label={queueName(q().queue)} />
        <Show when={q().bottleneck}>
          <span class="badge badge-sm badge-soft badge-warning" data-testid="bottleneck">Bottleneck</span>
        </Show>
        <Show when={q().backlog_growing}>
          <span class="badge badge-sm badge-soft badge-error" data-testid="backlog-growing">Falling behind</span>
        </Show>
        <Show when={q().basis === "estimated"}>
          <Tooltip as="span" tabIndex={0} class="badge badge-sm badge-ghost" data-testid="queue-estimated" content={BASIS_TEXT.estimated}>Estimated</Tooltip>
        </Show>
      </div>
      <Bar label="Actual" ratio={q().actual_utilization} testid="actual" scaleAt={q().scale_at} />
      <Show
        when={q().forecast_utilization !== undefined}
        fallback={
          <Show when={!kind()}>
            <div class="text-xs text-faint" data-testid="forecast-none">{q().calibrated ? "No forecast" : "Not yet calibrated"}</div>
          </Show>
        }
      >
        <Bar label="Forecast" ratio={q().forecast_utilization} testid="forecast" scaleAt={q().scale_at} />
      </Show>
      <div class="flex min-w-0 flex-col text-xs">
        <Show when={q().counted_in}>
          {(c) => <span class="text-muted" data-testid="counted-in">Part of {queueName(c()).toLowerCase()}</span>}
        </Show>
        <Show when={q().headroom !== undefined && !q().counted_in}>
          <span><span class="text-muted">Headroom </span><span class="font-data tnum" data-testid="headroom">{pct(q().headroom!)}</span></span>
        </Show>
        <Show when={SCALE_TEXT[q().scale_action]}>
          {(t) => <span class="font-medium" data-testid="scale-action">{t()}</span>}
        </Show>
      </div>
      <Show when={!q().counted_in && (keepUpText(q()) || targetText(q()))}>
        <p class="text-xs md:col-span-full" data-testid="queue-limit">
          <Show when={keepUpText(q())}>{(t) => <span data-testid="keep-up">{t()}</span>}</Show>
          <Show when={targetText(q())}>{(t) => <span class="text-muted" data-testid="target">{keepUpText(q()) ? " " : ""}{t()}</span>}</Show>
        </p>
      </Show>
    </li>
  );
}

function Bar(props: { label: string; ratio?: number; testid: string; scaleAt?: number }) {
  return (
    <Show when={props.ratio !== undefined}>
      <div class="flex min-w-0 flex-col gap-1" data-testid={props.testid}>
        <div class="flex items-baseline justify-between text-xs">
          <span class="text-muted">{props.label}</span>
          <span class="font-data tnum" data-testid={`${props.testid}-value`}>{pct(props.ratio!)}</span>
        </div>
        <div class="h-2 overflow-hidden rounded-full bg-base-300" role="meter" aria-label={props.label} aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(props.ratio! * 100)}>
          <div class={`h-full rounded-full ${FILL[toneOf(props.ratio!, props.scaleAt)]}`} style={{ width: barWidth(props.ratio!) }} />
        </div>
      </div>
    </Show>
  );
}

// One sizing figure, by the server's state for it: a number when calibrated,
// a plain note when not yet, and "Not used" when the role never needs it, so
// no cell is left blank to read as missing.
function Figure(props: { state: string; children: JSX.Element }) {
  return (
    <td class="text-right font-data tnum">
      <Show when={props.state === "calibrated"}>{props.children}</Show>
      <Show when={props.state === "not_yet_calibrated"}>
        <span class="font-sans text-faint" data-testid="role-uncalibrated">Not yet calibrated</span>
      </Show>
      <Show when={props.state === "not_used"}>
        <span class="font-sans text-faint" data-testid="role-not-used">{NOT_USED_TEXT}</span>
      </Show>
    </td>
  );
}

function Roles(props: { body: Capacity }) {
  const plan = () => props.body.plan;
  const gaps = () => plan()?.gaps ?? [];
  const disk = () => (props.body.roles ?? []).map(diskNote).find((n) => n);
  return (
    <Card testid="roles" label="Sizing" hint="What each role needs to run the forecast load under each queue's target. Cores are an estimate today: the CPU the load takes over 70%. A server's cores are each server's.">
      <Show when={plan()}>
        {(p) => <p class="text-sm" data-testid="plan">{planText(p())}</p>}
      </Show>
      <Show when={gaps().length > 0}>
        <div role="alert" class="alert alert-warning alert-soft text-sm" data-testid="plan-gaps">
          <ul class="flex flex-col gap-1">
            <For each={gaps()}>{(g) => <li data-testid="plan-gap" data-queue={g.queue}>{gapText(g)}</li>}</For>
          </ul>
        </div>
      </Show>
      <table class="table table-sm">
        <thead>
          <tr>
            <th>Role</th>
            <th class="text-right">Cores</th>
            <th class="text-right">Memory</th>
            <th class="text-right">Disk</th>
          </tr>
        </thead>
        <tbody>
          <For each={props.body.roles ?? []} keyed={(r) => r.role}>
            {(r) => (
              <tr data-testid="role" data-role={r().role}>
                <td>{r().role}</td>
                <Figure state={r().cores_state}>{fmtCores(r().cores)}</Figure>
                <Figure state={r().ram_state}>{fmtBytes(r().ram_bytes)}</Figure>
                <Figure state={r().disk_state}>
                  {fmtBytes(r().disk_bytes)}
                  <Show when={diskWhen(r())}>
                    {(w) => <span class="block font-sans text-xs text-faint" data-testid="disk-when">{w()}</span>}
                  </Show>
                </Figure>
              </tr>
            )}
          </For>
        </tbody>
      </table>
      <Show when={disk()}>
        {(t) => <p class="text-xs text-faint" data-testid="disk-note">{t()}</p>}
      </Show>
      <Show when={costHostsText(props.body.cost_hosts)}>
        {(t) => <p class="text-xs text-faint" data-testid="cost-hosts">{t()}</p>}
      </Show>
    </Card>
  );
}

// A list that is empty takes no space at all. name, when given, turns each
// item's key into the words shown.
function NameList(props: { testid: string; label: string; hint: string; items: string[] | null | undefined; name?: (key: string) => string }) {
  return (
    <Show when={(props.items ?? []).length > 0}>
      <Card testid={props.testid} label={props.label} hint={props.hint}>
        <ul class="flex flex-wrap gap-2">
          <For each={props.items ?? []}>
            {(n) => <li class={["badge badge-soft", { "font-data": !props.name }]}>{props.name ? props.name(n) : n}</li>}
          </For>
        </ul>
      </Card>
    </Show>
  );
}

// NotCalibrated says what the unit-cost table has no measurement for, in
// grouped plain words; the server's exact keys stay behind a disclosure for a
// reader who wants them.
function NotCalibrated(props: { keys: string[] | null | undefined }) {
  return (
    <Show when={(props.keys ?? []).length > 0}>
      <Card testid="not-calibrated" label="Not yet calibrated" hint="Figures the unit-cost table has no measurement for. Each is left out of the forecast, never counted as free.">
        <ul class="flex flex-col gap-1 text-sm">
          <For each={missingGroups(props.keys)} keyed={(g) => g.label}>
            {(g) => (
              <li data-testid="missing-group">
                <span class="font-medium">{g().label}: </span>
                <span class="text-muted">{g().items.join("; ")}</span>
              </li>
            )}
          </For>
        </ul>
        <Collapsible title={<span class="text-xs text-muted">Exact keys ({(props.keys ?? []).length})</span>} contentClass="pt-2">
          <ul class="flex flex-wrap gap-2">
            <For each={props.keys ?? []}>{(n) => <li class="badge badge-soft badge-sm font-data">{n}</li>}</For>
          </ul>
        </Collapsible>
      </Card>
    </Show>
  );
}

// WhatIfForm: volumes in, the queues they load back, nothing changed. The rail
// is the Drawer's; the body registers what it does.
function WhatIfForm(props: { close: () => void }) {
  const types = useRead(systemTypesQuery);
  const [rows, setRows] = createSignal<TypeRow[]>([{ type: "", count: "" }]);
  const [standards, setStandards] = createSignal("");
  const [drivers, setDrivers] = createSignal("");
  const [basis, setBasis] = createSignal<Basis>("install");
  const [touched, setTouched] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const [result, setResult] = createSignal<Capacity | null>(null);
  const draft = () => ({ rows: rows(), standards: standards(), drivers: drivers(), basis: basis() });
  const errors = () => whatIfErrors(draft());
  const shown = (k: WhatIfKey) => (touched() ? errors()[k] : undefined);
  const patch = (i: number, p: Partial<TypeRow>) => setRows(rows().map((r, j) => (j === i ? { ...r, ...p } : r)));

  async function submit() {
    setTouched(true);
    if (whatIfProblems(draft()).length) return;
    setBusy(true);
    setErr(null);
    try {
      setResult(await sizeCapacity(whatIfBody(draft())));
    } catch (e) {
      setErr(capacityRefusal(e));
    } finally {
      setBusy(false);
    }
  }

  useFormActions().bind({
    submitLabel: "Size it",
    submitIcon: Sliders,
    submit: () => void submit(),
    busy,
    problems: () => whatIfProblems(draft()),
    problemsAction: "size the deployment",
    onAttempt: () => setTouched(true),
    cancel: props.close,
    cancelLabel: "Close",
  });

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm" data-testid="whatif-error">{err()}</div>
      </Show>
      <FieldRow label="Systems" info="How many systems of each type to size for." hint={shown("systems")}>
        <div class="flex flex-col gap-2">
          {/* A For with keyed={false}, not a keyed For: a row is its position, so a keystroke that replaces the
              row object updates the same input instead of rebuilding it (and losing focus). */}
          <For keyed={false} each={rows()}>
            {(r, i) => (
              <div class="flex items-center gap-2" data-testid="whatif-row">
                <select class="select select-bordered min-w-0 flex-1" aria-label="System type" value={r().type} onChange={(e) => patch(i, { type: e.currentTarget.value })} disabled={busy()}>
                  <option value="">{types.isPending ? "Loading types..." : "Choose a type..."}</option>
                  <For each={types.data ?? []}>{(t) => <option value={t.name}>{entityLabel(t)}</option>}</For>
                </select>
                <input class="input input-bordered w-24 font-data" inputmode="numeric" autocomplete="off" aria-label="Count" placeholder="count" value={r().count} onInput={(e) => patch(i, { count: e.currentTarget.value })} disabled={busy()} />
                <Show when={rows().length > 1}>
                  <Button square size="sm" icon={Trash} label="Remove this type" onClick={() => setRows(rows().filter((_, j) => j !== i))} />
                </Show>
              </div>
            )}
          </For>
          <div>
            <Button size="sm" icon={Plus} onClick={() => setRows([...rows(), { type: "", count: "" }])}>Add a type</Button>
          </div>
        </div>
      </FieldRow>
      <FieldRow label="Load per system" info="This install's load is what its own systems poll and evaluate now; a lab can run many times a typical system's. The bench's corporate load is the evaluation bench's fleet: what a typical corporate system brings.">
        <SegmentedControl
          label="Load per system"
          options={BASIS_OPTIONS}
          value={basis()}
          onChange={(v) => setBasis(v as Basis)}
          disabled={busy()}
          data-testid="whatif-basis-choice"
        />
      </FieldRow>
      <FieldRow label="Standards" info="Standards bound to each system." hint={shown("standards")}>
        <input class="input input-bordered w-full" inputmode="numeric" autocomplete="off" placeholder="Same as now" value={standards()} onInput={(e) => setStandards(e.currentTarget.value)} disabled={busy()} />
      </FieldRow>
      <FieldRow label="Drivers" info="Drivers in use." hint={shown("drivers")}>
        <input class="input input-bordered w-full" inputmode="numeric" autocomplete="off" placeholder="Same as now" value={drivers()} onInput={(e) => setDrivers(e.currentTarget.value)} disabled={busy()} />
      </FieldRow>
      <Show when={result()}>{(r) => <CapacityView body={r()} whatIf />}</Show>
    </form>
  );
}


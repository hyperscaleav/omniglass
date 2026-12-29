import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useNavigate } from "../lib/base";
import { revalidated, setRead, useRead } from "../lib/read";
import FieldRow from "./FieldRow";
import { Zap } from "./icons";
import { useFormActions } from "../lib/formactions";
import { commandTypesQuery } from "../lib/command_types";
import { propertiesQuery } from "../lib/properties";
import { metricTypesQuery } from "../lib/metric_types";
import { commandControls, tableRowsOf, initialDraft, rangeWords, readDraft, type ControlSpec, type Draft } from "../lib/command_form";
import { componentInstancesQuery } from "../lib/component_instances";
import {
  PHASE_WORDS,
  commandQuery,
  commandsPollMs,
  componentCommandsQuery,
  inFlight,
  issueCommand,
  phaseBadge,
  type IssueCommand,
} from "../lib/commands";
import { commandsOverPrefix } from "../lib/timeline_reads";
import { pushToast } from "../lib/toast";
import { describeError } from "../lib/format";
import { createFormSave, whenGone } from "../lib/leave_guard";

// IssueCommandForm (#1155): tell a component to do something. The type is one
// a driver attached to the component binds (only those reach it); its value
// and params are controls generated from the schemas of the type it targets and
// of its own params (lib/command_form, #2466): a select for an enum, a number
// with its range and unit, a switch for a boolean, free text only for a free
// string, and none for a fire-and-forget command. Issuing records the command and closes the
// drawer; a toast follows the command live (queued, delivered, awaiting its
// reply or observation, then settled, failed or timed out) and opens its row in
// the component's commands.
export default function IssueCommandForm(props: { component: string; name: string; componentId?: string; types: string[]; close: () => void }): JSX.Element {
  const navigate = useNavigate();
  const catalog = useRead(commandTypesQuery);
  // The types a command targets describe its value (an enum, a range, a unit).
  // A caller who cannot read them gets the free-text value of old, not an error.
  const properties = useRead(propertiesQuery, undefined, { retry: false });
  const metrics = useRead(metricTypesQuery, undefined, { retry: false });
  const [typeName, setTypeName] = createSignal(props.types.length === 1 ? props.types[0] : "");
  // Only what was typed is held, under the command and component it was typed
  // for: the choices being read again changes neither (#4203).
  const owner = () => `${props.component}\n${typeName()}`;
  const [typed, setTyped] = createSignal<{ owner: string; values: Draft }>({ owner: "", values: {} });
  const [touched, setTouched] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);

  const chosen = createMemo(() => (catalog.data ?? []).find((t) => t.name === typeName()));
  const target = () => chosen()?.target_metric_type ?? chosen()?.target_property_type;
  // A type that acts on one instance (instance_param) picks it from the rows
  // its target's table holds on this component (the architect's ruling of
  // 2026-11-30 on #2910): the instance read, live then missing.
  const instancesOf = () => props.componentId ?? props.component;
  const rowsQ = useRead(componentInstancesQuery, () => !!chosen()?.instance_param && !!target() && ([instancesOf(), target()] as const), { retry: false });
  const rows = createMemo(() => tableRowsOf((rowsQ.data ?? []).find((x) => x.key === target())));
  const controls = createMemo(() => {
    const ct = chosen();
    return ct ? commandControls(ct, { properties: properties.data, metrics: metrics.data }, rows()) : [];
  }, { equals: (a, b) => JSON.stringify(a) === JSON.stringify(b) });
  // A control nobody has touched starts afresh: a switch off, the rest empty.
  const draft = createMemo<Draft>(() => ({ ...initialDraft(controls()), ...(typed().owner === owner() ? typed().values : {}) }));
  const read = createMemo(() => readDraft(controls(), draft()));
  const ready = () => !!chosen() && !read().error;

  // A field's refusal shows once it has been typed in or the form was tried.
  const shows = (field: string) => (touched() || (draft()[field] ?? "") !== "") && !!read().errors[field];
  const set = (field: string, v: string) => setTyped((t) => ({ owner: owner(), values: { ...(t.owner === owner() ? t.values : {}), [field]: v } }));

  // The form says the command went itself, so a closed panel adds nothing.
  const saves = createFormSave(() => {});
  const gone = whenGone();
  useFormActions().bind({
    tell: saves.tell,
    submitLabel: "Issue",
    submitIcon: Zap,
    submit: () => void submit(),
    busy,
    disabled: () => !ready(),
    cancel: props.close,
  });

  async function submit() {
    setTouched(true);
    if (!ready()) return;
    setBusy(true);
    setErr(null);
    try {
      const r = read();
      const body: IssueCommand = { command_type: typeName() };
      if (r.value !== undefined) body.value = r.value;
      if (r.params) body.params = r.params;
      let cmd!: Awaited<ReturnType<typeof issueCommand>>;
      await saves.run(async () => {
        cmd = await issueCommand(props.component, body);
      });
      setRead(commandQuery, [props.component, cmd.id], cmd);
      await revalidated(componentCommandsQuery.keyFor(props.component));
      // The Timeline's Commands lane reads by window, under its own keys; the
      // component is addressed by name or id, so both are refreshed.
      for (const owner of new Set([props.component, props.componentId ?? props.component])) {
        await revalidated(commandsOverPrefix(owner));
      }
      const where = props.componentId ?? props.component;
      pushToast({
        tone: "info",
        title: `${cmd.command_type} issued to ${props.name}`,
        body: () => <CommandToastBody component={props.component} id={cmd.id} />,
        action: { label: "Open", reads: true, onClick: () => navigate(`/components/${encodeURIComponent(where)}?tab=timeline&command=${cmd.id}`) },
        ttlMs: 20_000,
      });
      if (!gone()) props.close();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const infoFor = (c: ControlSpec) =>
    c.field === "value"
      ? `What it sets: ${target()}.${c.description ? ` ${c.description}` : ""} The command settles when the component's reply or the next observation of ${target()} agrees, within its ${chosen()?.settle_window_seconds ?? 0}s settle window.`
      : c.description;

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm" data-testid="issue-command-error"><span>{err()}</span></div>
      </Show>
      <FieldRow
        label="Command"
        info="What to tell the component. Only the commands a driver attached to one of its endpoints binds are offered: those are the ones that reach it."
      >
        <select class="select select-bordered w-full font-data" aria-required="true" value={typeName()} onChange={(e) => { setTypeName(e.currentTarget.value); setTyped({ owner: "", values: {} }); setTouched(false); }} disabled={busy()}>
          <option value="" disabled>Choose a command...</option>
          <For each={props.types}>{(t) => <option value={t}>{t}</option>}</For>
        </select>
      </FieldRow>
      <For each={controls()}>
        {(c) => (
          <FieldRow
            label={c.label.charAt(0).toUpperCase() + c.label.slice(1)}
            info={infoFor(c)}
            hint={(shows(c.field) ? read().errors[c.field] : undefined) ?? (c.kind === "number" ? rangeWords(c) : undefined)}
          >
            <ControlInput c={c} value={draft()[c.field] ?? ""} onChange={(v) => set(c.field, v)} onBlur={() => setTouched(true)} disabled={busy()} invalid={shows(c.field)} />
          </FieldRow>
        )}
      </For>
    </form>
  );
}

// ControlInput renders one generated control. No native min/max/required: the
// refusal is readDraft's, shown in the field's hint (validation-guard).
function ControlInput(props: { c: ControlSpec; value: string; onChange: (v: string) => void; onBlur: () => void; disabled: boolean; invalid: boolean }): JSX.Element {
  const c = props.c;
  if (c.kind === "select") {
    return (
      <select class="select select-bordered w-full font-data" aria-required={c.required ? "true" : "false"} aria-invalid={props.invalid ? "true" : "false"} value={props.value} onChange={(e) => props.onChange(e.currentTarget.value)} onBlur={props.onBlur} disabled={props.disabled}>
        <option value="" disabled>Choose...</option>
        <For each={c.options}>{(o) => <option value={o} selected={o === props.value}>{c.labels?.[o] ?? o}</option>}</For>
      </select>
    );
  }
  if (c.kind === "switch") {
    return (
      <input type="checkbox" role="switch" class="toggle toggle-sm" checked={props.value === "on"} onChange={(e) => props.onChange(e.currentTarget.checked ? "on" : "off")} disabled={props.disabled} />
    );
  }
  if (c.kind === "number") {
    // The unit rides in the hint under the field (its range with its unit), so
    // the input stays the one labelable element FieldRow points its label at.
    return (
      <input
        class="input input-bordered w-full font-data"
        aria-required={c.required ? "true" : "false"}
        aria-invalid={props.invalid ? "true" : "false"}
        inputmode={c.integer ? "numeric" : "decimal"}
        placeholder={c.unit}
        value={props.value}
        onInput={(e) => props.onChange(e.currentTarget.value)}
        onBlur={props.onBlur}
        disabled={props.disabled}
      />
    );
  }
  return (
    <input class="input input-bordered w-full font-data" aria-required={c.required ? "true" : "false"} aria-invalid={props.invalid ? "true" : "false"} value={props.value} onInput={(e) => props.onChange(e.currentTarget.value)} onBlur={props.onBlur} disabled={props.disabled} />
  );
}

// CommandToastBody follows one command live inside its toast: its phase, and
// once terminal, why.
function CommandToastBody(props: { component: string; id: number }): JSX.Element {
  const q = useRead(commandQuery, () => [props.component, props.id], {
    refetchInterval: (data) => commandsPollMs(data ? [data] : [{ status: "issued" }]),
  });
  return (
    <Show when={q.data}>
      {(c) => (
        <span class="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-[12px]" data-testid="command-toast">
          <span class={`badge badge-sm ${phaseBadge(c().phase)}`}>{PHASE_WORDS[c().phase]}</span>
          <Show when={!inFlight(c()) && c().reason}>
            <span class="text-base-content/70">{c().reason}</span>
          </Show>
        </span>
      )}
    </Show>
  );
}

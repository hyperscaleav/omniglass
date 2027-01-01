import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FieldRow from "./FieldRow";
import KVStacked from "./KVStacked";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import ExpressionField from "./ExpressionField";
import Button from "./Button";
import Picker from "./ui/Picker";
import Collapsible from "./ui/Collapsible";
import Truncate from "./ui/Truncate";
import { PreviewResult } from "./CorrelationChange";
import { Bell, Plus, Save } from "./icons";
import { createIdentity, entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { describeError } from "../lib/format";
import { eventRulesQuery } from "../lib/event_rules";
import { eventTypesQuery } from "../lib/event_types";
import { severityLevelsQuery } from "../lib/severity";
import {
  EFFECTS,
  correlationDraftErrors,
  correlationDraftFrom,
  correlationRulesQuery,
  createCorrelationBody,
  createCorrelationRule,
  emptyCorrelationDraft,
  previewCorrelationRule,
  previewNewBody,
  updateCorrelationBody,
  type CorrelationChange,
  type CorrelationDraft,
  type CorrelationPreview,
  type CorrelationRule,
  type CorrelationType,
} from "../lib/correlation_rules";
import {
  autoPicks,
  canCause,
  catches,
  connectionChoices,
  connectionPicked,
  eventOptions,
  eventPatch,
  eventValue,
  neverMatches,
  pickConnection,
  sentence,
  whereAnswered,
  type EventOption,
  type Known,
  type Which,
} from "../lib/correlation_form";

export const CORRELATION_HINTS = {
  page:
    "A correlation rule says one event caused another, so the alarms group and whoever can open the cause is told once, or that two events are related, so each shows the other. An advanced feature for admins: one rule covers every alarm, there are no caps, and a wide one can hide a real fault.",
  first: "An event is named by the event rule or event type that stands for it. A bell marks one that also raises an alarm.",
  event: "The alarm being explained. An event is named by the event rule that raises it; the rule matches on the value it reads. A Related to rule can name any event type.",
  cause: "The other event. For Caused by, the alarm that explains the first.",
  effect: "What the cause's alarm does to its component, as its severity level says.",
  where: "How the second is connected to the first. Any one of the ticked will do.",
  hear: "One message groups the second alarm under the first, and whoever can open the first is told about it alone. Both shown together only links them.",
  side: "Where the cause sits from the event: upstream is something it depends on, downstream something that depends on it. Downstream explains a port's alarm by what is plugged into it, once that has a cause of its own.",
  joined: "What the connection between the two components carries. Any one of the ticked will do.",
  samePort: "The cause is about the very port the connection comes from.",
  within: "The longest time between the two events, from 1m to 168h.",
  when: "Narrows what the other fields picked: the rule fits only where this is true. It reads the values saved as each alarm opened.",
  type: "Caused by groups the alarm under its cause, and whoever can open the cause is told about the cause alone. Related to only shows the two on each other: nothing is grouped or held back.",
  enabled: "On or off. A change is for new alarms; you see what it would do first.",
  copyOf: "The shipped rule this one was copied from. Switching this on offers to switch that one off.",
} as const;

// The answers to the third question. Each is a type of rule.
const HEAR: { type: CorrelationType; label: string; small: string }[] = [
  { type: "caused_by", label: "One message about the cause", small: "Caused by" },
  { type: "related_to", label: "Both shown together", small: "Related to" },
];

// CorrelationForm writes a rule from three questions: what happens first, then
// what happens and where, and what people should hear. Each answer opens the
// next. It writes a new rule, a copy (start) or a change to a saved one (rule).
// A new rule is saved switched off; a change is handed to onChange, which
// previews it before it is made.
export default function CorrelationForm(p: {
  rule?: CorrelationRule;
  start?: CorrelationDraft;
  // The shipped rules a new one can start from.
  shipped?: () => CorrelationRule[];
  names: () => string[];
  onChange?: (change: CorrelationChange, rule: CorrelationRule) => void;
  onSaved: (r: CorrelationRule) => void;
}): JSX.Element {
  const opened = p.rule;
  const editing = !!opened;
  const start = opened ? correlationDraftFrom(opened) : (p.start ?? emptyCorrelationDraft());
  const ident = createIdentity({ display: start.label, name: start.name || undefined });
  const [d, setD] = createSignal<CorrelationDraft>(start);
  // The draft always holds a type; typed is whether somebody answered it.
  const [typed, setTyped] = createSignal(editing || !!p.start);
  const [from, setFrom] = createSignal("");
  const [whenOk, setWhenOk] = createSignal<boolean | undefined>(undefined);
  const [more, setMore] = createSignal(!!start.when || !!start.description);
  const [touched, setTouched] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);
  const [preview, setPreview] = createSignal<{ of: string; answer: CorrelationPreview } | null>(null);
  const [previewing, setPreviewing] = createSignal(false);

  const eventRules = useRead(eventRulesQuery);
  const eventTypes = useRead(eventTypesQuery, () => [] as const, { retry: false });
  const levels = useRead(severityLevelsQuery);
  const events = createMemo(() => eventOptions(eventRules.data ?? [], eventTypes.data ?? []));
  const known = (): Known => ({ events: events(), rules: eventRules.data ?? [], levels: levels.data ?? [] });

  const draft = (): CorrelationDraft => ({ ...d(), name: ident.name(), label: ident.display() });
  const set = (patch: Partial<CorrelationDraft>) => setD((was) => ({ ...was, ...patch }));
  // A pick answers a question, so it sets what follows from it. A pick that
  // leaves nothing to be caused asks the third question again.
  function pick(patch: Partial<CorrelationDraft>, answersType = false) {
    const next = { ...d(), ...patch };
    const asks = !answersType && next.type === "caused_by" && !canCause(next);
    if (asks) setTyped(false);
    if (answersType) setTyped(true);
    setD({ ...next, ...autoPicks(next, known()) });
  }

  function startFrom(name: string) {
    setFrom(name);
    const r = p.shipped?.().find((x) => x.name === name);
    setD(r ? { ...correlationDraftFrom(r), name: "", label: "", description: "", copyOf: "" } : emptyCorrelationDraft());
    setTyped(!!r);
  }

  const first = () => eventValue(d(), "first");
  const second = () => eventValue(d(), "second");
  const asked = () => ({
    second: !!first() || !!second(),
    where: !!second(),
    hear: !!second() && whereAnswered(d()),
    rest: typed() && !!second() && whereAnswered(d()),
  });

  const errors = createMemo(() => {
    const e: Record<string, string | undefined> = { ...correlationDraftErrors(draft(), editing) };
    if (e.relatedKey) e.relatedKey = "Pick the event.";
    if (e.eventKey) e.eventKey = "Pick the second event.";
    if (e.protocols) e.protocols = "Pick where.";
    if (!typed()) e.type = "Pick what people should hear.";
    if (!editing && !e.name && p.names().includes(ident.name().trim())) e.name = "A rule already has this name.";
    return Object.fromEntries(Object.entries(e).filter(([, v]) => v)) as Record<string, string>;
  });
  const whenReady = () => !d().when.trim() || whenOk() === true;
  const valid = () => Object.keys(errors()).length === 0 && whenReady();
  const shown = (k: string) => (
    <Show when={touched() && errors()[k]}>{(m) => <span class="text-[11px] text-error">{m()}</span>}</Show>
  );
  function check(): boolean {
    setTouched(true);
    if (!whenReady()) setMore(true);
    return valid();
  }

  useFormActions().bind({
    submitLabel: editing ? "Preview and save" : "Create rule",
    submitIcon: editing ? Save : Plus,
    submit: () => void submit(),
    busy,
  });

  // A preview answers for the draft it was asked about, and goes as that changes.
  const question = () => JSON.stringify(previewNewBody(draft()));
  const answer = () => (preview()?.of === question() ? preview()!.answer : undefined);
  async function ask() {
    if (!check()) return;
    setPreviewing(true);
    setFormErr(null);
    const of = question();
    try {
      const got = await previewCorrelationRule(previewNewBody(draft()));
      setPreview(() => ({ of, answer: got }));
    } catch (e) {
      setFormErr(describeError(e));
    }
    setPreviewing(false);
  }

  async function submit() {
    if (!check()) return;
    setFormErr(null);
    if (opened) {
      const change = updateCorrelationBody(draft(), opened);
      if (Object.keys(change).length === 0) p.onSaved(opened);
      else p.onChange?.(change, opened);
      return;
    }
    setBusy(true);
    try {
      const made = await createCorrelationRule(createCorrelationBody(draft()));
      await revalidated(correlationRulesQuery.key);
      p.onSaved(made);
    } catch (e) {
      setFormErr(describeError(e));
    }
    setBusy(false);
  }

  return (
    <form class="flex flex-col gap-5" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm" data-testid="correlation-form-error"><span>{formErr()}</span></div>
      </Show>

      <Show when={!editing && !p.start && p.shipped}>
        <FieldRow label="Start from" info="A blank rule, or the answers of one that ships with Omniglass.">
          <select ref={bindSelectValue(from, () => p.shipped?.())} class="select select-bordered w-full" onChange={(e) => startFrom(e.currentTarget.value)}>
            <option value="">Blank</option>
            <For each={p.shipped?.()}>{(r) => <option value={r.name}>{entityLabel(r)}</option>}</For>
          </select>
        </FieldRow>
      </Show>

      {/* The sentence, and what is wrong with it, stay in sight while it is changed. */}
      <Show when={first()}>
        <div class="sticky -top-5 z-10 -mx-5 -my-2 flex flex-col gap-2 bg-base-100 px-5 py-2">
          <p class="rounded-box border border-base-300 bg-base-200 px-3 py-2 text-sm leading-relaxed" data-testid="correlation-sentence" aria-live="polite">
            <For each={sentence(d(), events(), typed())} keyed={false}>
              {(part) => <span class={{ "font-semibold": !!part().event }}>{part().text}</span>}
            </For>
          </p>
          <Show when={eventRules.isSuccess}>
            <For each={neverMatches(d(), known())} keyed={false}>
              {(problem) => (
                <div role="status" class="alert alert-warning alert-soft flex items-center justify-between gap-3 text-sm" data-testid="correlation-problem">
                  <span>{problem().message}</span>
                  <Show when={problem().fix}>{(fix) => <Button intent="quiet" onClick={() => set(fix().patch)}>{fix().label}</Button>}</Show>
                </div>
              )}
            </For>
          </Show>
        </div>
      </Show>

      <EventQuestion which="first" label="What happens first?" draft={d()} events={events()} reads={[["event rules", eventRules], ["event types", eventTypes]]} onPick={(v) => pick(eventPatch("first", v))} error={shown("relatedKey")} />

      <Show when={asked().second}>
        <EventQuestion which="second" label="Then what happens?" draft={d()} events={events()} reads={[["event rules", eventRules], ["event types", eventTypes]]} onPick={(v) => pick(eventPatch("second", v))} error={shown("eventKey")} />
      </Show>

      <Show when={asked().where}>
        <fieldset class="flex flex-col gap-1.5">
          <legend class="mb-1.5"><Eyebrow label="Where" hint={CORRELATION_HINTS.where} /></legend>
          <For each={connectionChoices(d())} keyed={(c) => c.value}>
            {(c) => (
              <label class="flex items-center gap-2 text-sm">
                <input type="checkbox" class="checkbox checkbox-sm" checked={connectionPicked(d(), c())} onChange={(e) => pick(pickConnection(d(), c(), e.currentTarget.checked))} />
                <span class="first-letter:uppercase">{c().label}</span>
                <Show when={c().side === "downstream"}><span class="badge badge-ghost badge-sm">downstream</span></Show>
              </label>
            )}
          </For>
          {shown("protocols")}
          <div class="mt-1.5 flex max-w-40 flex-col gap-1">
            <FieldRow label="Within" info={CORRELATION_HINTS.within}>
              <input class="input input-bordered w-full font-data" value={d().timeLimit} onInput={(e) => set({ timeLimit: e.currentTarget.value })} />
            </FieldRow>
            {shown("timeLimit")}
          </div>
        </fieldset>
      </Show>

      <Show when={asked().hear}>
        <fieldset class="flex flex-col gap-1.5">
          <legend class="mb-1.5"><Eyebrow label="What should people hear?" hint={CORRELATION_HINTS.hear} /></legend>
          <For each={HEAR}>
            {(h) => {
              const off = () => h.type === "caused_by" && !canCause(d());
              return (
                <label class={["flex items-center gap-2 text-sm", { "text-faint": off() }]}>
                  <input type="radio" class="radio radio-sm disabled:opacity-40" name="correlation-type" disabled={off()} checked={typed() && d().type === h.type} onChange={() => pick({ type: h.type }, true)} />
                  <span>{h.label}</span>
                  <span class="badge badge-ghost badge-sm">{h.small}</span>
                  <Show when={off()}><InfoTip label="Caused by" text="One message needs an alarm on both sides, and a connection between them." /></Show>
                </label>
              );
            }}
          </For>
          {shown("type")}
        </fieldset>
      </Show>

      <Show when={asked().rest}>
        <Catches draft={d()} events={events()} />

        {/* A new Related to rule has no preview: its links are not previewed (#4579). */}
        <Show when={!editing && d().type === "caused_by"}>
          <div class="flex flex-col gap-3">
            <div><Button reads intent="quiet" loading={previewing()} onClick={() => void ask()}>Preview</Button></div>
            <Show when={answer()}>{(x) => <PreviewResult preview={x()} />}</Show>
          </div>
        </Show>

        <div class="grid gap-3 sm:grid-cols-2">
          <FieldRow bind="label" info="A friendly name for this rule; optional.">
            <input class="input input-bordered w-full" value={ident.display()} onInput={(e) => ident.setDisplay(e.currentTarget.value)} />
          </FieldRow>
          <Show when={!editing} fallback={<KVStacked bind="name" mono value={opened!.name} hint="How the API and CLI address this rule; it cannot be changed." />}>
            <div class="flex flex-col gap-1">
              <FieldRow bind="name" info="How the API and CLI address this rule: lowercase letters, digits and hyphens.">
                <input class="input input-bordered w-full font-data" value={ident.name()} onInput={(e) => ident.setName(e.currentTarget.value)} aria-required="true" />
              </FieldRow>
              {shown("name")}
            </div>
          </Show>
        </div>

        <Collapsible title={<span class="text-[12px] font-semibold uppercase tracking-wide text-muted">More options</span>} open={more()} onOpenChange={setMore} contentClass="mt-3 flex flex-col gap-4">
          <Show when={d().side !== "same_system"}>
            <label class="flex items-center gap-2 text-sm">
              <input type="checkbox" class="checkbox checkbox-sm" checked={d().side === "downstream" || d().samePort} disabled={d().side === "downstream" && d().type === "caused_by"} onChange={(e) => set({ samePort: e.currentTarget.checked })} />
              <span>Same port</span>
              <InfoTip label="same port" text={CORRELATION_HINTS.samePort} />
            </label>
          </Show>
          {/* An effect is an alarm's, so an event type has none. */}
          <Show when={!d().relatedType}>
            <FieldRow label="First alarm's effect" info={CORRELATION_HINTS.effect}>
              <select ref={bindSelectValue(() => d().effect, () => EFFECTS)} class="select select-bordered w-full" onChange={(e) => set({ effect: e.currentTarget.value })}>
                <For each={EFFECTS}>{(x) => <option value={x.value}>{x.label}</option>}</For>
              </select>
            </FieldRow>
          </Show>
          <FieldRow label="When" info={CORRELATION_HINTS.when}>
            <ExpressionField site="correlation" keyless sampleKey="" label="When" placeholder="event.product == related_event.product" value={d().when} onInput={(when) => set({ when })} onCheck={setWhenOk} />
          </FieldRow>
          <FieldRow label="Description">
            <input class="input input-bordered w-full" value={d().description} onInput={(e) => set({ description: e.currentTarget.value })} />
          </FieldRow>
        </Collapsible>
      </Show>
    </form>
  );
}

// ---- the questions ----------------------------------------------------------

// Each question is its own part, so a wizard can ask them one at a time (#4584).

function EventQuestion(p: {
  which: Which;
  label: string;
  draft: CorrelationDraft;
  events: EventOption[];
  reads: Parameters<typeof Picker>[0]["read"];
  onPick: (value: string) => void;
  error: JSX.Element;
}): JSX.Element {
  const value = () => eventValue(p.draft, p.which);
  const chosen = () => p.events.find((e) => e.value === value());
  // A value the draft holds that nothing raises is still offered, as itself.
  const options = createMemo(() =>
    [...p.events, ...(value() && !chosen() ? [{ value: value(), label: value(), description: "", alarm: false }] : [])].map((e) => ({
      value: e.value,
      label: e.label,
      detail: e.description || undefined,
      mark: e.alarm ? () => <span class="flex-none text-faint" role="img" aria-label="raises an alarm"><Bell size={12} /></span> : undefined,
    })),
  );
  return (
    <div class="flex min-w-0 flex-col gap-1">
      <Eyebrow label={p.label} hint={p.which === "first" ? CORRELATION_HINTS.first : undefined} />
      <Picker fit aria-label={p.label} placeholder="Pick an event" options={options()} value={value() || null} onChange={(v) => v && p.onPick(v)} read={p.reads} />
      <Show when={chosen()?.description}>{(text) => <Truncate class="text-[12px] text-muted" text={text()} />}</Show>
      {p.error}
    </div>
  );
}

// Catches is the rule read back as what it would take and what it would leave.
function Catches(p: { draft: CorrelationDraft; events: EventOption[] }): JSX.Element {
  const list = () => catches(p.draft, p.events);
  return (
    <div class="grid gap-3 text-sm sm:grid-cols-2" data-testid="correlation-catches">
      <For each={[["Catches", "yes"], ["Does not catch", "no"]] as const}>
        {([title, k]) => (
          <div class="flex flex-col gap-1">
            <Eyebrow label={title} />
            <ul class="flex flex-col gap-1">
              <For each={list()[k]}>{(line) => <li class="text-[13px] text-base-content/80">{line}</li>}</For>
            </ul>
          </div>
        )}
      </For>
    </div>
  );
}

import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FieldRow from "./FieldRow";
import KVStacked from "./KVStacked";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import ExpressionField from "./ExpressionField";
import { EXPRESSION_HELP } from "../lib/expressionEditor";
import Button from "./Button";
import CorrelationPicture from "./CorrelationPicture";
import { Counts, PreviewResult, sameOutcomes } from "./CorrelationChange";
import { Plus, Save } from "./icons";
import { createIdentity, entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { describeError } from "../lib/format";
import { eventRulesQuery } from "../lib/event_rules";
import { eventTypesQuery } from "../lib/event_types";
import { severityLevelsQuery } from "../lib/severity";
import {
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
import { eventOptions, neverMatches, sameAs, sentence, setType, withNames, type Known } from "../lib/correlation_form";
import { propertiesQuery } from "../lib/properties";

export const CORRELATION_HINTS = {
  page:
    "A correlation rule says one event caused another, so the alarms group and whoever can open the cause is told once, or that two events are related, so each shows the other. An advanced feature for admins: one rule covers every alarm, there are no caps, and a wide one can hide a real fault.",
  event: "What the rule explains. An event is named by the event rule that raises it; the rule matches on the value it reads. A Related to rule can name any event type.",
  cause: "The other side. For Caused by, the alarms that explain the first.",
  effect: "What the cause's alarm does to its component, as its severity level says.",
  side: "Where the cause sits from the event: upstream is something it depends on, downstream something that depends on it.",
  joined: "What the connection between the two components carries. Any one of them will do.",
  samePort: "The event is about the very outlet or port the connection comes from.",
  within: "The longest time between the two events, from 1m to 168h.",
  type: "Caused by groups the alarm under its cause, and whoever can open the cause is told about the cause alone. Related to only shows the two on each other: nothing is grouped or held back.",
  enabled: "On or off. A change is for new alarms; you see what it would do first.",
  copyOf: "The shipped rule this one was copied from. Switching this on offers to switch that one off.",
  when: "Anything else the rule needs to be true, such as that every component a switch connects is down. It reads the values saved as each alarm opened.",
} as const;

// What each type is, said by who is told.
export const TYPE_CARDS: { type: CorrelationType; label: string; means: string }[] = [
  { type: "caused_by", label: "Caused by", means: "Grouped. Whoever can open the root alarm is told about it alone." },
  { type: "related_to", label: "Related to", means: "Shown on each other. People are told about both, as before." },
];

// CorrelationForm writes a rule on its picture: events upstream and downstream,
// the connection and time limit between them, and the type. It writes a new
// rule, a copy (start) or a change to a saved one (rule). A new rule is saved
// switched off; a change is handed to onChange, which previews it before it is
// made.
export default function CorrelationForm(p: {
  rule?: CorrelationRule;
  start?: CorrelationDraft;
  // Every saved rule: a new one says when one already does what it would.
  rules?: () => CorrelationRule[];
  onChange?: (change: CorrelationChange, rule: CorrelationRule) => void;
  onSaved: (r: CorrelationRule) => void;
}): JSX.Element {
  const opened = p.rule;
  const editing = !!opened;
  const start = opened ? correlationDraftFrom(opened) : (p.start ?? emptyCorrelationDraft());
  const ident = createIdentity({ display: start.label, name: start.name || undefined });
  const [d, setD] = createSignal<CorrelationDraft>(start);
  const [whenOk, setWhenOk] = createSignal<boolean | undefined>(undefined);
  const [touched, setTouched] = createSignal(false);
  // A new rule's type is chosen before anything else; a saved or copied one has it.
  const [picked, setPicked] = createSignal(editing || !!p.start);
  // A preview needs no name, so only a save asks for one.
  const [saving, setSaving] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);
  const [preview, setPreview] = createSignal<{ of: string; answer: CorrelationPreview; without?: CorrelationPreview } | null>(null);
  const [previewing, setPreviewing] = createSignal(false);

  const eventRules = useRead(eventRulesQuery);
  const eventTypes = useRead(eventTypesQuery, () => [] as const, { retry: false });
  const levels = useRead(severityLevelsQuery);
  const properties = useRead(propertiesQuery, () => [] as const, { retry: false });
  // Only what the rule opened with: the picker offers alarms and event types.
  const held = [...start.upper, ...start.lower].map((l) => l.value);
  const events = createMemo(() => withNames(eventOptions(eventRules.data ?? [], eventTypes.data ?? []), held, properties.data ?? []));
  const known = (): Known => ({ events: events(), rules: eventRules.data ?? [], levels: levels.data ?? [] });

  const draft = (): CorrelationDraft => ({ ...d(), name: ident.name(), label: ident.display() });
  const change = (next: (was: CorrelationDraft) => CorrelationDraft) => setD((was) => next(was));

  const fresh = !editing && !p.start;
  const twin = () => (fresh && sentence(d(), events()).length > 0 ? sameAs(d(), p.rules?.() ?? []) : undefined);

  const errors = createMemo(() => {
    const e: Record<string, string | undefined> = { ...correlationDraftErrors(draft(), editing) };
    if (!editing && !e.name && (p.rules?.() ?? []).some((r) => r.name === ident.name().trim())) e.name = "A rule already has this name.";
    return Object.fromEntries(Object.entries(e).filter(([, v]) => v)) as Record<string, string>;
  });
  const whenReady = () => !d().when.trim() || whenOk() === true;
  const valid = (keys: string[] = Object.keys(errors())) => keys.length === 0 && whenReady();
  const shown = (k: string) => (
    <Show when={(k === "name" ? saving() : touched()) && errors()[k]}>{(m) => <span class="text-[11px] text-error">{m()}</span>}</Show>
  );

  useFormActions().bind({
    submitLabel: editing ? "Preview and save" : "Create rule",
    submitIcon: editing ? Save : Plus,
    submit: () => void submit(),
    busy,
  });

  // A preview answers for the draft it was asked about, and goes as that changes.
  const question = () => JSON.stringify(previewNewBody(draft()));
  const answer = () => (preview()?.of === question() ? preview()! : undefined);
  async function ask() {
    setTouched(true);
    if (!valid(Object.keys(errors()).filter((k) => k !== "name"))) return;
    setPreviewing(true);
    setFormErr(null);
    const of = question();
    try {
      const body = previewNewBody(draft());
      const { when, ...plain } = body;
      // With an expression, ask again without it, so what it leaves out shows.
      const [got, without] = await Promise.all([previewCorrelationRule(body), when ? previewCorrelationRule(plain) : undefined]);
      setPreview(() => ({ of, answer: got, without }));
    } catch (e) {
      setFormErr(describeError(e));
    }
    setPreviewing(false);
  }

  async function submit() {
    setTouched(true);
    setSaving(true);
    if (!picked() || !valid()) return;
    setFormErr(null);
    if (opened) {
      const patch = updateCorrelationBody(draft(), opened);
      if (Object.keys(patch).length === 0) p.onSaved(opened);
      else p.onChange?.(patch, opened);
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

      <fieldset class="flex flex-col gap-2">
        <legend class="mb-2 flex items-center gap-1.5">
          <Eyebrow label="Type" hint={CORRELATION_HINTS.type} />
        </legend>
        <For each={TYPE_CARDS}>
          {(card) => (
            <label class="flex cursor-pointer items-start gap-2.5 rounded-box border border-base-content/20 px-3 py-2 text-sm has-checked:border-primary has-checked:bg-primary/10">
              <input type="radio" class="radio radio-sm mt-0.5" name="correlation-type" aria-label={card.label} checked={picked() && d().type === card.type} onChange={() => { setPicked(true); change((was) => setType(was, card.type)); }} />
              <span class="flex min-w-0 flex-col">
                <span class="font-medium">{card.label}</span>
                <span class="text-[12px] text-muted">{card.means}</span>
              </span>
            </label>
          )}
        </For>
        <Show when={touched() && !picked()}><span class="text-[11px] text-error">Pick the type first.</span></Show>
      </fieldset>

      {/* The rest of the form follows from the type. */}
      <Show when={picked()}>
        <div class="flex flex-col gap-5">
          <CorrelationPicture draft={d()} known={known()} change={change} error={shown} read={[["event rules", eventRules], ["event types", eventTypes]]} />

          <div class="flex flex-col gap-1.5">
            <span class="text-[12px] text-muted" data-testid="correlation-names">
              <code class="font-data text-base-content">related_event</code> is the {boxName(d(), d().sameSystem ? "upper" : d().root)} box,{" "}
              <code class="font-data text-base-content">event</code> the {boxName(d(), d().sameSystem || d().root === "upper" ? "lower" : "upper")} box.
            </span>
            <FieldRow label="Expression" help={EXPRESSION_HELP} hint={d().when ? undefined : "The example checks that the battery was nearly empty."}>
              <ExpressionField offer site="correlation" keyless sampleKey="" label="Expression" placeholder={'event.value["battery-charge"] < 0.1'} value={d().when} onInput={(when) => change((was) => ({ ...was, when }))} onCheck={setWhenOk} />
            </FieldRow>
          </div>

          <Show when={sentence(d(), events()).length > 0}>
            <p class="rounded-box border border-base-300 bg-base-200 px-3 py-2 text-sm leading-relaxed" data-testid="correlation-sentence" aria-live="polite">
              <Show when={!neverMatches(d(), known())} fallback={<span class="font-semibold text-warning">This rule would never match.</span>}>
                <For each={sentence(d(), events())} keyed={false}>
                  {(part) => <span class={{ "font-semibold": !!part().event }}>{part().text}</span>}
                </For>
              </Show>
            </p>
          </Show>

          <Show when={twin()}>
            {(r) => (
              <div role="status" class="alert alert-info alert-soft text-sm" data-testid="correlation-twin">
                <span><strong>{entityLabel(r())}</strong> already does this{r().enabled ? " and is on" : ", and is off"}.</span>
              </div>
            )}
          </Show>

          {/* A change is previewed as it is applied, so only a new rule asks here. */}
          <Show when={!editing}>
            <section class="flex flex-col gap-3" aria-label="Preview">
              <Eyebrow label="Preview" hint={PREVIEW_HINT} />
              <Show when={d().type === "caused_by"} fallback={<p class="text-sm text-muted">Related to links are not previewed.</p>}>
                <div><Button reads intent="quiet" loading={previewing()} onClick={() => void ask()}>Preview on your alarms</Button></div>
                <Show when={answer()}>
                  {(x) => (
                    <>
                      <PreviewResult preview={x().answer} />
                      <Show when={x().without}>
                        {(w) => (
                          <Show
                            when={!sameOutcomes(x().answer, w())}
                            fallback={<p class="text-sm text-muted" data-testid="correlation-without">The expression changes nothing here.</p>}
                          >
                          <section class="flex flex-col gap-2" aria-label="Without the expression" data-testid="correlation-without">
                            <Eyebrow label="Without the expression" />
                            <span class="text-[12px] text-muted">Open alarms</span>
                            <Counts o={w().open_alarms} stopping={false} />
                            <span class="text-[12px] text-muted">Last 7 days</span>
                            <Counts o={w().closed_alarms} stopping={false} past />
                          </section>
                          </Show>
                        )}
                      </Show>
                    </>
                  )}
                </Show>
              </Show>
            </section>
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
          <FieldRow label="Description">
            <input class="input input-bordered w-full" value={d().description} onInput={(e) => change((was) => ({ ...was, description: e.currentTarget.value }))} />
          </FieldRow>
          <Show when={!editing}>
            <p class="flex items-center gap-1.5 text-[12px] text-muted">
              Saved switched off.
              <InfoTip label="switched off" text={CORRELATION_HINTS.enabled} />
            </p>
          </Show>
        </div>
      </Show>
    </form>
  );
}

const PREVIEW_HINT = "What the rule would have done to your open alarms and those of the last 7 days, by the server's own matching. Nothing changes.";

const boxName = (d: CorrelationDraft, box: "upper" | "lower"): string => (d.sameSystem ? (box === "upper" ? "first" : "second") : box === "upper" ? "upstream" : "downstream");

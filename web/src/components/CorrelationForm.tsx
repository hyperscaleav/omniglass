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
import CorrelationLivePreview, { PREVIEW_HINT, useLivePreview } from "./CorrelationPreview";
import { Conditions, EventBlock } from "./CorrelationBlocks";
import { Plus, Save } from "./icons";
import { toast } from "./ui/Toast";
import { entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { describeError } from "../lib/format";
import { can, canFleet, useMe } from "../lib/auth";
import { eventRulesQuery } from "../lib/event_rules";
import { eventTypesQuery } from "../lib/event_types";
import { severityLevelsQuery } from "../lib/severity";
import { propertiesQuery } from "../lib/properties";
import { fleetAlarmsQuery } from "../lib/alarms";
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
  updateCorrelationRule,
  type CorrelationChange,
  type CorrelationDraft,
  type CorrelationRule,
  type CorrelationType,
} from "../lib/correlation_rules";
import { componentTypeByName, componentTypesQuery, resolveComponentTypeIcon } from "../lib/component_types";
import { componentsQuery } from "../lib/components";
import { productsQuery } from "../lib/products";
import { eventOptions, neverMatches, sameAs, withNames, type Known } from "../lib/correlation_form";
import {
  autoName,
  chosen,
  freeName,
  linesOf,
  pictureExamples,
  previewFacts,
  retype,
  whyNothing,
  type OpenAlarm,
} from "../lib/correlation_story";

export const CORRELATION_HINTS = {
  page:
    "A correlation rule says one event causes others, so their alarms roll up under it and whoever can open the cause is told once, or that two events are related, so each shows the other. An advanced feature for admins: one rule covers every alarm, there are no caps, and a wide one can hide a real fault.",
  type: "Causes: the alarms it causes roll up under it, and people who can open it get one message. Related to: each event shows the other, and nothing is held back.",
  when: "True when the events are to be linked. related_event is the one that sets things off, and event the one that follows.",
  name: "The name people see. The API and CLI name follows it.",
  enabled: "A rule that is off links nothing.",
  copyOf: "The shipped rule this was copied from. Turning this one on can turn that one off in the same step.",
} as const;

export const TYPE_CARDS: { type: CorrelationType; label: string; means: string }[] = [
  { type: "caused_by", label: "Causes", means: "One alarm, the rest roll up under it. One message." },
  { type: "related_to", label: "Related to", means: "Each shows the other. Each sends its own message." },
];

const EXAMPLE_WHEN = 'event.value["battery-charge"] < 0.1';

// CorrelationForm writes a rule as it is told: the type, a picture, the events
// that set it off, the conditions, then the events that follow. It writes a new
// rule, a copy (start) or a change to a saved one (rule). A new rule previews as
// it is filled in and is created from here; a change is handed to onChange,
// which previews it before it is made.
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
  const [d, setD] = createSignal<CorrelationDraft>(start);
  const [whenOk, setWhenOk] = createSignal<boolean | undefined>(undefined);
  const [touched, setTouched] = createSignal(false);
  // A new rule's type is chosen before anything else; a saved or copied one has it.
  const [picked, setPicked] = createSignal(editing || !!p.start);
  // The name follows the rule until a person writes one.
  const [typedLabel, setTypedLabel] = createSignal<string | undefined>(start.label === "" ? undefined : start.label);
  const [typedName, setTypedName] = createSignal<string | undefined>(start.name === "" ? undefined : start.name);
  const [naming, setNaming] = createSignal(editing || !!p.start);
  const [include, setInclude] = createSignal(false);
  const [offOriginal, setOffOriginal] = createSignal(true);
  const [usingExpression, setUsingExpression] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  const me = useMe();
  // A preview lists alarms.
  const canPreview = () => can(me.data, "alarm", "read");
  const canTurnOn = () => canFleet(me.data, "rule", "update") && canPreview();

  const eventRules = useRead(eventRulesQuery);
  const eventTypes = useRead(eventTypesQuery, () => [] as const, { retry: false });
  const levels = useRead(severityLevelsQuery);
  const properties = useRead(propertiesQuery, () => [] as const, { retry: false });
  const alarms = useRead(fleetAlarmsQuery, () => [{}, 1] as const, { retry: false });
  // Only what the rule opened with: the picker offers alarms and event types.
  const held = [...start.upper, ...start.lower].map((l) => l.value);
  const events = createMemo(() => withNames(eventOptions(eventRules.data ?? [], eventTypes.data ?? []), held, properties.data ?? []));
  const known = (): Known => ({ events: events(), rules: eventRules.data ?? [], levels: levels.data ?? [] });

  // The open alarms by what they are about; undefined where not all were read.
  const open = createMemo((): OpenAlarm[] | undefined => {
    if (!alarms.data || alarms.data.more) return undefined;
    const keys = new Map((eventRules.data ?? []).map((r) => [r.id, r.sample_key]));
    return alarms.data.alarms.flatMap((a) => {
      const key = a.raised_by_rule_id ? keys.get(a.raised_by_rule_id) : undefined;
      return key && a.component_id ? [{ component: a.component_id, key, rolledUp: !!a.caused }] : [];
    });
  });
  const openCounts = createMemo(() => {
    const out = new Map<string, number>();
    for (const a of open() ?? []) out.set(a.key, (out.get(a.key) ?? 0) + 1);
    return out;
  });

  const taken = () => (p.rules?.() ?? []).map((r) => r.name);
  const auto = () => autoName(d(), events());
  const label = () => typedLabel() ?? auto();
  const name = () => typedName() ?? (label() ? freeName(label(), taken()) : "");
  const draft = (): CorrelationDraft => ({ ...d(), name: name(), label: label() });
  const change = (next: (was: CorrelationDraft) => CorrelationDraft) => {
    setInclude(false);
    setD((was) => next(was));
  };

  const fresh = !editing && !p.start;
  const complete = () => linesOf(d(), "trigger").length > 0 && linesOf(d(), "follow").length > 0 && chosen(d()).length > 0;
  const twin = () => (fresh && complete() ? sameAs(d(), p.rules?.() ?? []) : undefined);
  const dead = () => neverMatches(d(), known());

  const errors = createMemo(() => {
    const e: Record<string, string | undefined> = { ...correlationDraftErrors(draft(), editing) };
    if (!editing && !e.name && taken().includes(name().trim())) e.name = "A rule already has this name.";
    return Object.fromEntries(Object.entries(e).filter(([, v]) => v)) as Record<string, string>;
  });
  const whenReady = () => !d().when.trim() || whenOk() === true;
  const shown = (k: "protocols" | "timeLimit" | "name") => (
    <Show when={touched() && errors()[k]}>{(m) => <span class="text-[11px] text-error">{m()}</span>}</Show>
  );
  const eventsMissing = (part: "trigger" | "follow") => (touched() && linesOf(d(), part).length === 0 ? "Pick at least one event." : undefined);

  // ---- the preview ---------------------------------------------------------

  const asks = () => {
    if (editing || !canPreview() || !picked() || d().type !== "caused_by" || !complete() || errors().timeLimit || !whenReady() || dead()) return undefined;
    return previewNewBody({ ...d(), name: "x" });
  };
  const preview = useLivePreview(asks);
  const answer = () => preview.live().answer;
  const moves = () =>
    (answer()?.open_alarms.alarms ?? []).flatMap((m) =>
      m.to && !m.through
        ? [{ component: m.component_id, name: m.component, label: labels().get(m.component_id) ?? "", message: m.message, under: m.to.component_id, underName: m.to.component, underLabel: labels().get(m.to.component_id) ?? "", underAlarm: m.to.alarm_id }]
        : [],
    );
  const examples = createMemo(() => pictureExamples(moves()));
  const components = useRead(componentsQuery, () => [] as const, { retry: false });
  const products = useRead(productsQuery, () => [] as const, { retry: false });
  const componentTypes = useRead(componentTypesQuery, () => [] as const, { retry: false });
  const labels = createMemo(() => new Map((components.data ?? []).flatMap((c) => (c.label ? [[c.id, c.label] as const] : []))));
  // Each component's type icon, as the rest of the console draws it.
  const icons = createMemo(() => {
    const product = new Map((products.data ?? []).map((x) => [x.name, x.component_type]));
    const types = componentTypeByName(componentTypes.data ?? []);
    return new Map((components.data ?? []).map((c) => [c.id, resolveComponentTypeIcon(c.product ? product.get(c.product) : undefined, types)]));
  });
  const said = createMemo(() => new Map((alarms.data?.alarms ?? []).map((a) => [a.id, a.message])));
  const why = () => {
    const a = answer();
    return a ? whyNothing({ draft: d(), events: events(), answer: a, open: open() }) : "";
  };

  // ---- saving --------------------------------------------------------------

  // Include the open alarms as the person saw them: the rule is previewed again
  // by name, which gives the mark the change needs, and is refused a mark that
  // would move a different number.
  async function turnOn(made: CorrelationRule) {
    const off = p.start?.copyOf && offOriginal() ? { turn_off_original: true } : {};
    if (!include()) {
      await updateCorrelationRule(made, { enabled: true, ...off });
      return;
    }
    const seen = answer() ? previewFacts(answer()!) : undefined;
    const now = await previewCorrelationRule({ name: made.id, enabled: true, ...off });
    const facts = previewFacts(now);
    if (!now.preview || !seen || facts.rollUp !== seen.rollUp || facts.apart !== seen.apart) {
      throw new Error("The open alarms changed since the preview. Turn it on from the rule to see them again.");
    }
    await updateCorrelationRule(made, { enabled: true, ...off, include_open_alarms: true, preview: now.preview });
  }

  async function submit(on: boolean) {
    setTouched(true);
    const name = errors().name;
    if (name) setNaming(true);
    if (!picked() || Object.keys(errors()).length > 0 || !whenReady()) return;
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
      if (on) {
        // The rule is made either way, so what stops the turning on is told apart.
        try {
          await turnOn(made);
        } catch (e) {
          toast.error(`${entityLabel(made)} was created and is off`, { body: () => <>{describeError(e)}</> });
        }
      }
      await revalidated(correlationRulesQuery.key);
      p.onSaved(made);
    } catch (e) {
      setFormErr(describeError(e));
    }
    setBusy(false);
  }

  useFormActions().bind({
    submitLabel: editing ? "Save changes" : canTurnOn() ? "Create and turn on" : "Create, keep off",
    submitIcon: editing ? Save : Plus,
    submit: () => void submit(!editing && canTurnOn()),
    secondary: () => (!editing && canTurnOn() ? { label: "Create, keep off", onClick: () => void submit(false) } : undefined),
    busy,
  });

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(false); }}>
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
              <input type="radio" class="radio radio-sm mt-0.5" name="correlation-type" aria-label={card.label} checked={picked() && d().type === card.type} onChange={() => { setPicked(true); change((was) => retype(was, card.type)); }} />
              <span class="flex min-w-0 flex-col">
                <span class="font-medium">{card.label}</span>
                <span class="text-[12px] text-muted">{card.means}</span>
              </span>
            </label>
          )}
        </For>
        <Show when={touched() && !picked()}><span class="text-[11px] text-error">Pick a type.</span></Show>
      </fieldset>

      {/* The rest of the form follows from the type. */}
      <Show when={picked()}>
        <div class="flex flex-col gap-4">
          <EventBlock part="trigger" draft={d()} known={known()} change={change} openCounts={openCounts()} named={usingExpression() || !!d().when} error={eventsMissing("trigger")} read={[["event rules", eventRules], ["event types", eventTypes]]} />

          <Conditions draft={d()} change={change} error={shown}>
            <div onFocusIn={() => setUsingExpression(true)}>
              <FieldRow label="Expression, optional" help={EXPRESSION_HELP} hint={d().when ? undefined : "Example: only when its battery is nearly empty."}>
                <ExpressionField offer site="correlation" keyless sampleKey="" label="Expression" placeholder={EXAMPLE_WHEN} value={d().when} onInput={(when) => change((was) => ({ ...was, when }))} onCheck={setWhenOk} />
              </FieldRow>
            </div>
          </Conditions>

          <EventBlock part="follow" draft={d()} known={known()} change={change} openCounts={openCounts()} named={usingExpression() || !!d().when} error={eventsMissing("follow")} read={[["event rules", eventRules], ["event types", eventTypes]]} />

          <Show when={twin()}>
            {(r) => (
              <div role="status" class="alert alert-info alert-soft text-sm" data-testid="correlation-twin">
                <span><strong>{entityLabel(r())}</strong> already does this. It is {r().enabled ? "on" : "off"}.</span>
              </div>
            )}
          </Show>

          {/* One preview: the rule drawn, then what it would do to the alarms. */}
          <section class="flex flex-col gap-2" aria-label="Preview">
            <Eyebrow label="Preview" hint={PREVIEW_HINT} />
            <CorrelationPicture draft={d()} events={events()} examples={examples()} icons={icons()} alarmWords={said()} />
            {/* A change is previewed as it is applied, so only a new rule asks here. */}
            <Show when={!editing && complete()}>
              <Show when={d().type === "caused_by"} fallback={<p class="text-sm text-muted">No alarm rolls up or is held back. Links show once the rule is on.</p>}>
                <Show when={!dead()} fallback={<p class="text-sm font-semibold text-warning" data-testid="correlation-dead">This rule would never match.</p>}>
                  <Show when={canPreview()} fallback={<p class="text-sm text-muted">You need to read alarms to preview this.</p>}>
                    <Show when={!d().when.trim() || whenOk() !== false} fallback={<p class="text-sm text-muted">Fix the expression to see what rolls up.</p>}>
                      <CorrelationLivePreview live={preview.live()} retry={preview.retry} why={why} include={include()} onInclude={setInclude} labels={labels()} canInclude={canTurnOn()} />
                    </Show>
                  </Show>
                </Show>
              </Show>
            </Show>
          </section>

          <Show when={p.start?.copyOf}>
            {(original) => (
              <Show when={canTurnOn()}>
                <label class="flex items-center gap-2 text-sm">
                  <input type="checkbox" class="checkbox checkbox-sm" checked={offOriginal()} onChange={(e) => setOffOriginal(e.currentTarget.checked)} />
                  <span>Turn off <span class="font-medium">{entityLabel((p.rules?.() ?? []).find((r) => r.name === original()) ?? { name: original() })}</span> too</span>
                </label>
              </Show>
            )}
          </Show>

          <Show
            when={naming()}
            fallback={
              <div class="flex items-center justify-between gap-2">
                <div class="flex min-w-0 flex-col">
                  <Eyebrow label="Name" hint={CORRELATION_HINTS.name} />
                  <span class="text-sm" data-testid="correlation-name">{label() || "Fills in from the rule"}</span>
                </div>
                <Button intent="quiet" size="sm" reads onClick={() => setNaming(true)}>Edit name</Button>
              </div>
            }
          >
            <div class="grid gap-3 sm:grid-cols-2">
              <FieldRow bind="label" info={CORRELATION_HINTS.name}>
                <input class="input input-bordered w-full" value={label()} onInput={(e) => setTypedLabel(e.currentTarget.value)} />
              </FieldRow>
              <Show when={!editing} fallback={<KVStacked bind="name" mono value={opened!.name} hint="How the API and CLI address this rule; it cannot be changed." />}>
                <div class="flex flex-col gap-1">
                  <FieldRow bind="name" info="How the API and CLI address this rule: lowercase letters, digits and hyphens.">
                    <input class="input input-bordered w-full font-data" value={name()} onInput={(e) => setTypedName(e.currentTarget.value)} aria-required="true" />
                  </FieldRow>
                  {shown("name")}
                </div>
              </Show>
            </div>
            <FieldRow label="Description">
              <input class="input input-bordered w-full" value={d().description} onInput={(e) => change((was) => ({ ...was, description: e.currentTarget.value }))} />
            </FieldRow>
          </Show>
          <Show when={!editing && !canTurnOn()}>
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

// CorrelationRead is a saved rule as the form draws it, with nothing to press.
export function CorrelationRead(p: { rule: CorrelationRule }): JSX.Element {
  const eventRules = useRead(eventRulesQuery);
  const eventTypes = useRead(eventTypesQuery, () => [] as const, { retry: false });
  const levels = useRead(severityLevelsQuery);
  const properties = useRead(propertiesQuery, () => [] as const, { retry: false });
  const draft = createMemo(() => correlationDraftFrom(p.rule));
  const events = createMemo(() => withNames(eventOptions(eventRules.data ?? [], eventTypes.data ?? []), [...draft().upper, ...draft().lower].map((l) => l.value), properties.data ?? []));
  const known = (): Known => ({ events: events(), rules: eventRules.data ?? [], levels: levels.data ?? [] });
  return (
    <div class="flex flex-col gap-3">
      <EventBlock part="trigger" draft={draft()} known={known()} named={!!p.rule.when} />
      <Conditions draft={draft()}>
        <Show when={p.rule.when}>
          <div class="flex flex-col gap-1" aria-label="Expression" role="group">
            <Eyebrow label="Expression" hint={CORRELATION_HINTS.when} />
            <code class="break-all font-data text-[12px] text-base-content/80" data-testid="correlation-when">{p.rule.when}</code>
          </div>
        </Show>
      </Conditions>
      <EventBlock part="follow" draft={draft()} known={known()} named={!!p.rule.when} />
      <section class="flex flex-col gap-2" aria-label="Preview">
        <Eyebrow label="Preview" />
        <CorrelationPicture draft={draft()} events={events()} examples={[]} />
      </section>
    </div>
  );
}

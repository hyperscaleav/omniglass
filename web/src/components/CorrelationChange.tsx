import { For, Show, createEffect, createSignal, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { CorrelationMoveBody } from "../api/api.gen";
import Button from "./Button";
import ConfirmDialog from "./ui/ConfirmDialog";
import Eyebrow from "./Eyebrow";
import SeverityBadge from "./SeverityBadge";
import AlarmInstance from "./AlarmInstance";
import { linksOnly, previewCorrelationRule, type CorrelationChange, type CorrelationOutcome, type CorrelationPreview, type CorrelationRule } from "../lib/correlation_rules";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { withBase } from "../lib/base";
import { PILL_NEUTRAL } from "../lib/subscriptions";

// The preview of a change to a correlation rule (#4197), and the one dialog
// every change is made from (#3759): switching a rule on or off, saving a change
// to it, and deleting it. It says what the change would do to the open alarms
// and to those of the last seven days, and changes the open ones only when the
// person ticks that.

export const PREVIEW_HINTS = {
  open: "A change is for new alarms. The open ones stay as they are unless you include them. Notifies names who hears of an alarm once it comes apart.",
  closed: "What the change would have done to the alarms that cleared lately, by the connections there were then.",
  notSaved: "A value is saved as an alarm opens, and only once a rule that is on reads it. These opened before that, so the rule cannot check them.",
} as const;

const CHANGE_WORDS: Record<CorrelationMoveBody["change"], string> = {
  grouped: "would roll up",
  apart: "would come apart",
  moved: "would move",
  relinked: "would get a new cause",
};
// The same, of the alarms that have cleared.
const PAST_WORDS: Record<CorrelationMoveBody["change"], string> = {
  grouped: "would have rolled up",
  apart: "would have come apart",
  moved: "would have moved",
  relinked: "would have got a new cause",
};
const total = (o: CorrelationOutcome) => o.grouped + o.apart + o.moved + o.relinked;

// sameOutcomes is whether two previews would do the same: the same counts, and
// the same open alarms ending under the same roots.
export function sameOutcomes(a: CorrelationPreview, b: CorrelationPreview): boolean {
  const said = (o: CorrelationOutcome) =>
    JSON.stringify([o.grouped, o.apart, o.moved, o.relinked, (o.alarms ?? []).map((m) => `${m.alarm_id} ${m.to?.alarm_id ?? ""}`).sort()]);
  return said(a.open_alarms) === said(b.open_alarms) && said(a.closed_alarms) === said(b.closed_alarms);
}

// How many moves show before a person asks for the rest.
const FIRST_MOVES = 3;

// Counts is what one outcome does, as pills. apart is shown at zero when the
// change stops a rule, which is the number a person asks about then.
export function Counts(p: { o: CorrelationOutcome; stopping: boolean; past?: boolean }): JSX.Element {
  const words = (k: CorrelationMoveBody["change"]) => (p.past ? PAST_WORDS : CHANGE_WORDS)[k];
  const shown = () =>
    (["grouped", "apart", "moved", "relinked"] as const).filter((k) => p.o[k] > 0 || (k === "apart" && p.stopping));
  return (
    <div class="flex flex-wrap gap-1.5">
      <Show when={shown().length > 0} fallback={<span class="text-sm text-muted">No change</span>}>
        <For each={shown()}>{(k) => <span class={`${PILL_NEUTRAL} tabular-nums`} data-testid={`count-${k}`}>{p.o[k]} {words(k)}</span>}</For>
      </Show>
    </div>
  );
}

function NotSaved(p: { n: number }): JSX.Element {
  return (
    <Show when={p.n > 0}>
      <div class="flex items-center gap-1.5 text-sm text-warning" data-testid="not-saved">
        <span class="tabular-nums">{p.n} not checked: value not saved</span>
      </div>
    </Show>
  );
}

// Where an alarm stands: under a root, or on its own.
const Place = (p: { end?: { component: string; component_id: string } }) => (
  <Show when={p.end} fallback="on its own">
    {(e) => (
      <>
        under <a class="link" href={withBase(`/components/${e().component_id}`)}>{e().component}</a>
      </>
    )}
  </Show>
);

function Move(p: { m: CorrelationMoveBody }): JSX.Element {
  // Grouping holds messages back, so only an alarm that comes apart names who is
  // notified, and one that is grouped says nothing of who was.
  const told = () => (p.m.change === "apart" ? [...new Set((p.m.told ?? []).map((t) => (t.personal ? (t.recipient ?? "a person") : (t.target ?? t.channel))))] : []);
  return (
    <li class="flex flex-col gap-0.5 px-3 py-2">
      <span class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <SeverityBadge name={p.m.severity} size="xs" />
        <a class="min-w-0 break-all font-medium hover:underline" href={withBase(`/components/${p.m.component_id}`)}>{p.m.component}</a>
      </span>
      <span class="flex items-center justify-between gap-2">
        <span class="min-w-0 truncate text-[12px] text-muted">{p.m.message}<AlarmInstance instance={p.m.instance} /></span>
        <span class={`${PILL_NEUTRAL} flex-none`}>{CHANGE_WORDS[p.m.change]}</span>
      </span>
      <span class="text-[12px] text-muted">
        <span class="text-faint">Now:</span> <Place end={p.m.from} />
      </span>
      <span class="text-[12px]">
        <span class="text-faint">After:</span>{" "}
        <Show when={p.m.from && p.m.from.component_id === p.m.to?.component_id} fallback={<Place end={p.m.to} />}>
          same place, with a new cause
        </Show>
        {/* Another rule's doing: the one previewed never names this alarm. */}
        <Show when={p.m.through}>
          {(t) => (
            <span data-testid="correlation-through">
              , caused by <a class="link" href={withBase(`/components/${t().cause.component_id}`)}>{t().cause.component}</a> ({t().rule_label || t().rule})
            </span>
          )}
        </Show>
      </span>
      <span class="flex flex-wrap gap-x-3 text-[12px] text-faint">
        <Show when={told().length > 0}><span class="break-all">Notifies {told().join(", ")}</span></Show>
        <Show when={p.m.change !== "grouped" && p.m.already_told}><span>already told</span></Show>
      </span>
    </li>
  );
}

// PreviewResult is one preview's answer. include is the choice to take in the
// open alarms, drawn under them when the caller offers it.
export function PreviewResult(p: { preview: CorrelationPreview; include?: JSX.Element }): JSX.Element {
  const open = () => p.preview.open_alarms;
  const closed = () => p.preview.closed_alarms;
  const stopping = () => p.preview.enabled_now && !p.preview.enabled;
  const moves = () => open().alarms ?? [];
  const idle = () => !p.preview.enabled_now && !p.preview.enabled;
  const [all, setAll] = createSignal(false);
  const shown = () => (all() ? moves() : moves().slice(0, FIRST_MOVES));
  return (
    <div class="flex flex-col gap-4" data-testid="correlation-preview">
      <Show when={p.preview.failed}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>When failed on some alarms: {p.preview.failed}</span></div>
      </Show>
      <Show when={!idle()} fallback={<p class="text-sm text-muted">The rule is off. No alarm moves.</p>}>
        <section class="flex flex-col gap-2" aria-label="Open alarms">
          <Eyebrow label="Open alarms" hint={PREVIEW_HINTS.open} />
          <Counts o={open()} stopping={stopping()} />
          <NotSaved n={open().not_saved} />
          <Show when={moves().length > 0}>
            {/* Every alarm the server listed opens here: nobody agrees to a change they can't see. */}
            <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300" aria-label="Alarms this change moves">
              <For each={shown()} keyed={(m) => m.alarm_id}>{(m) => <Move m={m()} />}</For>
            </ul>
            <Show when={!all() && moves().length > FIRST_MOVES}>
              <div>
                <Button size="xs" intent="quiet" reads onClick={() => setAll(true)}>Show {moves().length - FIRST_MOVES} more</Button>
              </div>
            </Show>
            <Show when={total(open()) > moves().length}>
              <span class="text-[12px] text-faint">and {total(open()) - moves().length} more</span>
            </Show>
          </Show>
          {p.include}
        </section>
        <section class="flex flex-col gap-2" aria-label="Last 7 days">
          <Eyebrow label="Last 7 days" hint={PREVIEW_HINTS.closed} />
          <Counts o={closed()} stopping={false} past />
          <NotSaved n={closed().not_saved} />
          <Show when={closed().truncated}><span class="text-[12px] text-faint">Only the newest cleared alarms were checked.</span></Show>
          <Show when={closed().host_links_partial}><span class="text-[12px] text-faint">Removed host links are missing here.</span></Show>
        </section>
      </Show>
    </div>
  );
}

// LinksOnly stands where the preview would for a rule that only links events:
// it says what is sure, and that the links themselves are not listed.
function LinksOnly(p: { on: boolean; stopping: boolean }): JSX.Element {
  return (
    <div class="flex flex-col gap-1 text-sm text-muted" data-testid="links-only">
      <p>No alarm rolls up or is held back.</p>
      <Show when={p.on}><p>Its links are not previewed.</p></Show>
      <Show when={p.stopping}><p>Links already made stay.</p></Show>
    </div>
  );
}

export type Applied = { turnOffOriginal: boolean; include?: { include_open_alarms: true; preview: string } };

// CorrelationChangeDialog previews change to rule and applies it. original is
// the shipped rule a copy can switch off with it, ticked to begin with.
export default function CorrelationChangeDialog(p: {
  rule: CorrelationRule;
  change: CorrelationChange & { delete?: boolean };
  title: string;
  confirmLabel: string;
  original?: CorrelationRule;
  onApply: (how: Applied) => Promise<void>;
  onClose: () => void;
}): JSX.Element {
  // What was asked for as the dialog opened: it is made once per change.
  const rule = untrack(() => p.rule);
  const change = untrack(() => p.change);
  const original = untrack(() => p.original);
  const [turnOff, setTurnOff] = createSignal(!!original);
  const [include, setInclude] = createSignal(false);
  const [preview, setPreview] = createSignal<CorrelationPreview | null>(null);
  const [failed, setFailed] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [refused, setRefused] = createSignal<string | null>(null);
  const [asked, setAsked] = createSignal(0);
  let seq = 0;

  // A shipped original it turns off groups alarms, so that is previewed.
  const links = () => linksOnly(rule, change) && !turnOff();
  const on = () => !change.delete && (change.enabled ?? rule.enabled);

  createEffect(
    () => [turnOff(), asked()] as const,
    ([off]) => {
      const n = ++seq;
      setPreview(null);
      setFailed(null);
      setInclude(false);
      if (linksOnly(rule, change) && !off) return;
      previewCorrelationRule({ name: rule.id, ...change, ...(off ? { turn_off_original: true } : {}) }).then(
        (answer) => n === seq && setPreview(() => answer),
        (e) => n === seq && setFailed(describeError(e)),
      );
    },
  );

  const moving = () => (preview() ? total(preview()!.open_alarms) : 0);

  async function apply() {
    const shown = preview();
    if (!shown && !links()) return;
    setBusy(true);
    setRefused(null);
    try {
      await p.onApply({
        turnOffOriginal: turnOff(),
        ...(include() && shown?.preview ? { include: { include_open_alarms: true as const, preview: shown.preview } } : {}),
      });
    } catch (e) {
      setRefused(describeError(e));
      // The open alarms are not as previewed: show them as they are now.
      if ((e as { status?: number }).status === 409) setAsked((a) => a + 1);
    }
    setBusy(false);
  }

  return (
    <ConfirmDialog
      open
      onClose={() => !busy() && p.onClose()}
      title={p.title}
      confirmLabel={p.confirmLabel}
      tone={change.delete ? "danger" : "action"}
      onConfirm={() => void apply()}
      busy={busy()}
      disabled={!preview() && !links()}
      error={refused()}
    >
      <div class="flex flex-col gap-4">
        <Show when={original}>
          {(o) => (
            <label class="flex items-start gap-2 text-sm">
              <input type="checkbox" class="checkbox checkbox-sm mt-0.5" checked={turnOff()} onChange={(e) => setTurnOff(e.currentTarget.checked)} />
              <span>Turn off <span class="font-medium">{entityLabel(o())}</span> too</span>
            </label>
          )}
        </Show>
        <Show when={failed()}>
          <div role="alert" class="alert alert-error alert-soft text-sm"><span>{failed()}</span></div>
        </Show>
        <Show when={links()}>
          <LinksOnly on={on()} stopping={rule.enabled && !on()} />
        </Show>
        <Show when={preview()} fallback={<Show when={!failed() && !links()}><p class="text-sm text-faint">Checking alarms…</p></Show>}>
          {(shown) => (
            <PreviewResult
              preview={shown()}
              include={
                <Show when={shown().preview && moving() > 0}>
                  <label class="flex items-start gap-2 text-sm">
                    <input type="checkbox" class="checkbox checkbox-sm mt-0.5" checked={include()} onChange={(e) => setInclude(e.currentTarget.checked)} />
                    <span>Include the open alarms</span>
                  </label>
                </Show>
              }
            />
          )}
        </Show>
      </div>
    </ConfirmDialog>
  );
}

import { For, Show, createEffect, createMemo, createSignal, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead } from "../lib/read";
import Eyebrow from "./Eyebrow";
import FieldRow from "./FieldRow";
import Button from "./Button";
import Picker, { type PickerOption } from "./ui/Picker";
import type { Listed } from "./ListProblems";
import Tooltip from "./ui/Tooltip";
import { X } from "./icons";
import { entityLabel } from "../lib/entities";
import { describeError, fmtTime, rel } from "../lib/format";
import { productsQuery } from "../lib/products";
import { componentsQuery } from "../lib/components";
import { standardsQuery } from "../lib/standards";
import { systemsQuery } from "../lib/systems";
import { componentOptions } from "../lib/rule_form";
import type { PreviewAnswer, PreviewTone } from "../lib/rule_preview";
import { withBase } from "../lib/base";

// RulePreview is the one preview every rule kind takes (#3329), on its blade
// and in its form alike: a point picked (a product or component for a
// component rule, a standard or system for a system rule), else where the
// rule is bound, and the answer in one shape (lib/rule_preview): what was
// evaluated of how many, the cap when it bit, then a row per owner with what
// the rule would do there and the lines that say why. It writes nothing.

export type PreviewTier = "component" | "system";
export type PreviewPoint = { kind: "product" | "component" | "standard" | "system"; ref: string };

// parsePoint reads a picker value, kind:ref, into the body field a preview
// takes ({product: ref}); null for none.
export function parsePoint(v: string | null | undefined): PreviewPoint | null {
  if (!v) return null;
  const i = v.indexOf(":");
  return { kind: v.slice(0, i) as PreviewPoint["kind"], ref: v.slice(i + 1) };
}

// How long a preview may go unanswered before the button gives up.
export const previewWait = { ms: 30_000 };
// What a run throws when the rule is no longer the one on the page.
export const RULE_MOVED = Symbol("rule moved");

export const pointBody = (p: PreviewPoint | null): Record<string, string> => (p ? { [p.kind]: p.ref } : {});

const byLabel = <T extends { name: string; label?: string }>(xs: readonly T[] | undefined) => [...(xs ?? [])].sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)));

// usePointChoices is where a tier previews: a product (every component built
// from it) or one component; a standard (every system built to it) or one
// system built to a standard.
export function usePointChoices(tier: () => PreviewTier): { options: () => PickerOption[]; lists: () => Listed[] } {
  const comp = () => tier() === "component";
  const products = useRead(productsQuery, () => comp() && ([] as const));
  const components = useRead(componentsQuery, () => comp() && ([] as const));
  const standards = useRead(standardsQuery, () => !comp() && ([] as const));
  const systems = useRead(systemsQuery, () => !comp() && ([] as const));
  const lists = (): Listed[] => comp()
    ? [["products", products], ["components", components]]
    : [["standards", standards], ["systems", systems]];
  const options = createMemo<PickerOption[]>(() => comp()
    ? [
      ...byLabel(products.data).map((x) => ({ value: `product:${x.id}`, label: entityLabel(x), detail: "every component built from it", group: "Products" })),
      ...componentOptions(components.data ?? []).map((o) => ({ ...o, value: `component:${o.value}`, group: "Components" })),
    ]
    : [
      ...byLabel(standards.data).map((s) => ({ value: `standard:${s.id}`, label: entityLabel(s), detail: "every system built to it", group: "Standards" })),
      ...byLabel((systems.data ?? []).filter((s) => !!s.standard_id || !!s.standard))
        .map((s) => ({ value: `system:${s.path || s.name}`, label: entityLabel(s), detail: s.path || s.name, group: "Systems" })),
    ]);
  return { options, lists };
}

const TONE: Record<PreviewTone, string> = {
  fire: "badge-soft badge-error",
  clear: "badge-healthy",
  hold: "badge-ghost",
  write: "badge-soft badge-info",
  warn: "badge-soft badge-warning",
  quiet: "badge-ghost",
};

export default function RulePreview(p: {
  tier: PreviewTier;
  hint: string;
  // Asks the server; the point is the picker's.
  run: (point: PreviewPoint | null) => Promise<PreviewAnswer>;
  // Whether the draft can be asked about; a saved rule always can.
  ready?: boolean;
  // What the answer is about, beside the point: when its value changes, the
  // answer goes. A read that hands back an equal value keeps it.
  resetOn?: () => unknown;
  // The saved rule asked about, and how it stands. A change to the same
  // rule's standing while a preview is out drops the answer and says so.
  stands?: () => readonly [id: string, at: unknown] | undefined;
  // A form that keeps the point in its draft passes it in; a blade does not.
  point?: string | null;
  onPoint?: (v: string | null) => void;
  placeholder: string;
  pointHint?: string;
}): JSX.Element {
  const [own, setOwn] = createSignal<string | null>(null);
  const point = () => (p.onPoint ? p.point ?? null : own());
  const setPoint = (v: string | null) => (p.onPoint ? p.onPoint(v) : setOwn(v));
  const choices = usePointChoices(() => p.tier);
  const [answer, setAnswer] = createSignal<PreviewAnswer | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [failed, setFailed] = createSignal<string | null>(null);
  let section: HTMLElement | undefined;
  // One string, so equal values compare equal.
  const about = createMemo(() => JSON.stringify([point(), p.resetOn?.()]));
  // The request whose answer may still be shown. A change to what was asked
  // about leaves it behind (#4459), and the button is ready again.
  let turn = 0;
  // How the rule stood when the request out now was made.
  const stands = createMemo(() => { const s = p.stands?.(); return s ? { id: s[0], at: JSON.stringify(s[1]) } : undefined; });
  let asked: ReturnType<typeof stands>;
  let out = false;
  const [moved, setMoved] = createSignal(false);
  createEffect(about, () => {
    const now = untrack(stands);
    if (out && now && asked?.id === now.id && asked.at !== now.at) setMoved(true);
    out = false;
    turn++;
    setAnswer(null);
    setFailed(null);
    setBusy(false);
  }, { defer: true });
  createEffect(point, () => { setMoved(false); }, { defer: true });
  async function run() {
    const mine = ++turn;
    asked = untrack(stands);
    out = true;
    setMoved(false);
    setBusy(true);
    setFailed(null);
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      const gaveUp = new Promise<never>((_, no) => (timer = setTimeout(() => no({ detail: "The preview got no answer. Press Preview again." }), previewWait.ms)));
      const a = await Promise.race([p.run(parsePoint(untrack(point))), gaveUp]);
      if (mine !== turn) return;
      setAnswer(a);
      // The answer lands at the foot of a long blade or drawer: bring it up.
      section?.scrollIntoView?.({ block: "start", behavior: "smooth" });
    } catch (e) {
      if (mine !== turn) return;
      setAnswer(null);
      if (e === RULE_MOVED) setMoved(true);
      else setFailed(describeError(e));
    } finally {
      clearTimeout(timer);
      if (mine === turn) { out = false; setBusy(false); }
    }
  }
  return (
    <section ref={section} aria-label="Preview" class="flex flex-col gap-2 border-t border-base-300 pt-3">
      <Eyebrow
        label="Preview"
        hint={p.hint}
        right={<Button reads intent="quiet" size="xs" loading={busy()} disabled={p.ready === false} onClick={() => void run()}>Preview</Button>}
      />
      <FieldRow label="Preview at" info={p.pointHint}>
        <div class="flex items-center gap-1.5">
          <div class="min-w-0 flex-1">
            <Picker options={choices.options()} read={choices.lists()} value={point()} onChange={setPoint} aria-label="Preview at" placeholder={p.placeholder} />
          </div>
          <Show when={point()}>
            <Button reads square size="xs" icon={X} label="Clear the preview point" title="Clear" onClick={() => setPoint(null)} />
          </Show>
        </div>
      </FieldRow>
      <Show when={moved()}><p role="status" class="text-xs text-warning">The rule changed while the preview ran. Press Preview again.</p></Show>
      <Show when={failed()}>{(m) => <div role="alert" class="alert alert-error alert-soft text-sm"><span>{m()}</span></div>}</Show>
      <Show when={answer()}>{(a) => <PreviewAnswerView answer={a()} />}</Show>
    </section>
  );
}

// PreviewAnswerView renders one answer: the summary, the cap, any note on
// what the preview could not apply, then a row per owner.
export function PreviewAnswerView(p: { answer: PreviewAnswer }): JSX.Element {
  return (
    <div data-testid="preview-result" class="flex flex-col gap-2 text-sm">
      <span data-testid="preview-summary" class="text-[12px] text-muted">{p.answer.summary}</span>
      <For each={p.answer.shared}>{(n) => <span data-testid="preview-shared" class="text-[12px] text-faint">{n}</span>}</For>
      <Show when={p.answer.cap}>{(w) => <div data-testid="preview-truncated" class="alert alert-warning alert-soft text-[12px]"><span>{w()}</span></div>}</Show>
      <For each={p.answer.notes}>{(n) => <div data-testid="preview-note" class="alert alert-info alert-soft text-[12px]"><span>{n}</span></div>}</For>
      <Show when={p.answer.owners.length > 0}>
        <div class="max-h-96 divide-y divide-base-300 overflow-y-auto rounded-box border border-base-300">
          <For each={p.answer.owners}>
            {(o) => (
              <div data-testid="preview-owner" class="flex flex-col gap-1 px-3 py-2">
                {/* The owner and its outcome hold one line (a long name is cut, the whole of it
                    a hover away); where it sits and whether it is bound go beneath. */}
                <span class="flex min-w-0 items-center gap-2">
                  <Tooltip as="span" class="min-w-0 truncate" content={o.owner}>
                    <a href={withBase(o.href)} class="link link-hover font-medium">{o.owner}</a>
                  </Tooltip>
                  <Show when={o.outcome}>
                    <span data-testid="preview-outcome" class={`badge badge-sm ml-auto flex-none whitespace-nowrap ${TONE[o.tone]}`}>{o.outcome}</span>
                  </Show>
                </span>
                <Show when={o.where || o.note}>
                  <span class="flex flex-wrap gap-x-2 text-[11px] text-faint">
                    <Show when={o.where}><span>in {o.where}</span></Show>
                    <Show when={o.note}><span>{o.note}</span></Show>
                  </span>
                </Show>
                <Show when={o.error}>{(e) => <span class="text-xs text-warning">{e()}</span>}</Show>
                <Show when={o.partial}><span class="text-[11px] text-faint">The cap stopped the preview partway through it.</span></Show>
                <Show when={o.lines.length > 0}>
                  <ul class="flex max-h-40 flex-col gap-0.5 overflow-y-auto">
                    <For each={o.lines}>
                      {(l) => (
                        <li data-testid="preview-line" class={`flex gap-x-2 gap-y-0.5 text-[12px] ${l.stacked ? "flex-col items-start" : "items-start"}`}>
                          <Show when={l.badge}>
                            <span class={`badge badge-xs h-auto min-h-4 flex-none whitespace-normal ${TONE[l.tone ?? "quiet"]}`}>{l.badge}</span>
                          </Show>
                          <span class={`min-w-0 break-words ${l.tone === "quiet" && !l.badge ? "text-faint" : "font-data"}`}>{l.text}</span>
                          <Show when={l.parts}>
                            {(parts) => (
                              <span class="flex flex-wrap gap-x-3 gap-y-0.5 font-data text-[11px] text-muted">
                                <For each={parts()}>{(w) => <Tooltip as="span" data-testid="preview-part" class="max-w-full overflow-hidden text-ellipsis whitespace-nowrap" content={w}>{w}</Tooltip>}</For>
                              </span>
                            )}
                          </Show>
                          <Show when={l.at}>
                            {(at) => <Tooltip as="span" tabIndex={0} class="ml-auto flex-none text-[11px] text-faint" content={fmtTime(at())}>{rel(at())}</Tooltip>}
                          </Show>
                        </li>
                      )}
                    </For>
                  </ul>
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}

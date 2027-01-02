import { For, Show, createEffect, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { previewCorrelationRule, type CorrelationPreview as Answer } from "../lib/correlation_rules";
import { previewFacts, type PreviewFacts } from "../lib/correlation_story";
import type { PreviewCorrelationRuleInputBody } from "../api/api.gen";

// The preview that follows the form (#3759): the server's own matching, asked
// again after each pause, never worked out here.

export const PREVIEW_PAUSE_MS = 600;

export type Live = { state: "idle" | "asking" | "done" | "failed"; answer?: Answer; without?: Answer; error?: string };

// useLivePreview asks about body once it has stayed the same for a pause. One
// question is out at a time: a newer one waits for it, and an answer to a
// question since changed is dropped. undefined asks nothing.
export function useLivePreview(body: () => PreviewCorrelationRuleInputBody | undefined) {
  const [live, setLive] = createSignal<Live>({ state: "idle" });
  const [again, setAgain] = createSignal(0);
  let latest = "";
  let due = "";
  let busy = false;
  const ask = async (question: string) => {
    const full = JSON.parse(question) as PreviewCorrelationRuleInputBody;
    const { when, ...plain } = full;
    try {
      const answer = await previewCorrelationRule(full);
      // With an expression, ask again without it, so what it leaves out shows.
      const without = when && question === latest ? await previewCorrelationRule(plain) : undefined;
      if (question === latest) setLive({ state: "done", answer, without });
    } catch (e) {
      if (question === latest) setLive({ state: "failed", error: describeError(e) });
    }
  };
  const run = async () => {
    if (busy) return;
    busy = true;
    while (due) {
      const question = due;
      due = "";
      await ask(question);
    }
    busy = false;
  };
  createEffect(
    () => {
      const b = body();
      return [b ? JSON.stringify(b) : "", again()] as const;
    },
    ([question]) => {
      latest = question;
      due = "";
      if (!question) {
        setLive({ state: "idle" });
        return;
      }
      setLive({ state: "asking" });
      const t = setTimeout(() => {
        due = question;
        void run();
      }, PREVIEW_PAUSE_MS);
      return () => clearTimeout(t);
    },
  );
  return { live, retry: () => setAgain((n) => n + 1) };
}

const PREVIEW_HINT = "What the rule would do to your open alarms, by the server's own matching. Nothing changes.";
const OPEN_HINT = "Left unticked, the rule is for new alarms, and the open ones stay as they are.";
const WEEK_HINT = "What the rule would have done to alarms that have cleared, by the relationships there were then.";

const plural = (n: number) => (n === 1 ? "this open alarm" : `these ${n} open alarms`);

export default function CorrelationLivePreview(p: {
  live: Live;
  retry: () => void;
  // Each component's label, by id, where it has one.
  labels?: ReadonlyMap<string, string>;
  // Why nothing would move, asked only when nothing does.
  why: () => string;
  include: boolean;
  onInclude: (on: boolean) => void;
  // Whether this person's Create and turn on can include them.
  canInclude: boolean;
}): JSX.Element {
  const facts = (): PreviewFacts | undefined => (p.live.answer ? previewFacts(p.live.answer, p.live.without) : undefined);
  return (
    <section class="flex flex-col gap-2" aria-label="Preview" aria-live="polite" data-testid="correlation-live-preview">
      <Eyebrow label="Preview" hint={PREVIEW_HINT} />
      <Show when={p.live.state === "asking"}>
        <span class="flex items-center gap-2 text-sm text-muted">
          <span class="loading loading-spinner loading-xs" /> Checking alarms…
        </span>
      </Show>
      <Show when={p.live.state === "failed"}>
        <div role="alert" class="alert alert-error alert-soft flex flex-wrap items-center justify-between gap-2 text-sm">
          <span>The preview didn't load. {p.live.error}</span>
          <Button intent="quiet" size="xs" reads onClick={p.retry}>Try again</Button>
        </div>
      </Show>
      <Show when={p.live.state === "done" && facts()}>
        {(f) => (
          <div class="flex flex-col gap-2" data-testid="correlation-preview">
            <Show when={p.live.answer!.failed}>
              <div role="alert" class="alert alert-warning alert-soft text-sm">{p.live.answer!.failed}</div>
            </Show>
            <Show
              when={f().rollUp + f().apart + f().leftOut.length > 0}
              fallback={
                <div class="rounded-box border border-base-300 bg-base-200 px-3 py-2 text-sm" data-testid="correlation-why">
                  <strong class="block">No open alarm matches yet.</strong>
                  {p.why()}
                </div>
              }
            >
              <div class="flex flex-wrap gap-1.5">
                <Show when={f().rollUp}>
                  <span class="badge badge-soft badge-primary">{f().rollUp} would roll up</span>
                </Show>
                <Show when={f().apart}>
                  <span class="badge badge-ghost">{f().apart} would stand alone</span>
                </Show>
                <Show when={f().leftOut.length}>
                  <span class="badge badge-ghost">{f().leftOut.length} left out</span>
                </Show>
              </div>
              <Names facts={f()} labels={p.labels} />
              <Show when={p.canInclude && f().rollUp + f().apart > 0}>
                <label class="flex items-center gap-2 text-sm">
                  <input type="checkbox" class="checkbox checkbox-sm" checked={p.include} onChange={(e) => p.onInclude(e.currentTarget.checked)} />
                  <span>Include {plural(f().rollUp + f().apart)}</span>
                  <InfoTip label="the open alarms" text={OPEN_HINT} />
                </label>
              </Show>
            </Show>
            <span class="flex items-center gap-1.5 text-[12px] text-muted">
              Last 7 days: {f().week ? `${f().week} would have rolled up` : "none"}
              <InfoTip label="the last 7 days" text={WEEK_HINT} />
            </span>
          </div>
        )}
      </Show>
    </section>
  );
}

// A component by its label where it has one, its name on hover.
function Who(p: { id: string; name: string; labels?: ReadonlyMap<string, string> }): JSX.Element {
  const shown = () => entityLabel({ name: p.name, label: p.labels?.get(p.id) });
  return (
    <Show when={shown() !== p.name} fallback={p.name}>
      <Tooltip as="span" tabIndex={0} content={p.name}>{shown()}</Tooltip>
    </Show>
  );
}

// What the alarm says, and which endpoint or port it is about.
const about = (m: { message: string; instance?: string }) => (m.instance ? `${m.message}, ${m.instance}` : m.message);

// The alarms by what they would go under.
function Names(p: { facts: PreviewFacts; labels?: ReadonlyMap<string, string> }): JSX.Element {
  const roots = () => [...new Set(p.facts.up.map((m) => m.to!.alarm_id))].map((id) => p.facts.up.filter((m) => m.to!.alarm_id === id));
  return (
    <details class="rounded-box border border-base-300 text-sm">
      <summary class="cursor-pointer px-3 py-1.5">Show names</summary>
      <ul class="flex flex-col divide-y divide-base-300 border-t border-base-300">
        <For each={roots()} keyed={false}>
          {(group) => (
            <li class="px-3 py-1.5">
              <span class="font-medium">
                Under <Who id={group()[0]!.to!.component_id} name={group()[0]!.to!.component} labels={p.labels} />
              </span>
              <ul class="ml-3 border-l border-base-300 pl-2">
                <For each={group()} keyed={false}>
                  {(m) => (
                    <li class="text-[13px]">
                      <Who id={m().component_id} name={m().component} labels={p.labels} /> <span class="text-muted">{about(m())}</span>
                      {/* Another rule's doing: the one being written never names this alarm. */}
                      <Show when={m().through}>
                        {(t) => (
                          <span class="block text-[12px] text-faint">
                            caused by <Who id={t().cause.component_id} name={t().cause.component} labels={p.labels} /> ({t().rule_label || t().rule})
                          </span>
                        )}
                      </Show>
                    </li>
                  )}
                </For>
              </ul>
            </li>
          )}
        </For>
        <For each={p.facts.leftOut} keyed={false}>
          {(m) => (
            <li class="px-3 py-1.5 text-[13px]" data-testid="correlation-left-out">
              <span class="font-medium">
                <Who id={m().component_id} name={m().component} labels={p.labels} />
              </span>{" "}
              <span class="text-muted">{about(m())}</span>
              <span class="block text-[12px] text-muted">Stands alone. The expression is false for it</span>
            </li>
          )}
        </For>
      </ul>
    </details>
  );
}

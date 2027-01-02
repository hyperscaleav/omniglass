import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Dynamic } from "@solidjs/web";
import Button from "./Button";
import { resolveIcon } from "./icons";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import { eventLabel, spoken, type EventOption } from "../lib/correlation_form";
import { chosen, followWhere, linesOf, triggerWhere, type Example, type Part } from "../lib/correlation_story";
import type { CorrelationDraft } from "../lib/correlation_rules";

// A correlation rule drawn (#3759): what sets it off on top, what follows
// below, the relationship between. With a preview that would roll something up
// it names those, each in alarm, and says it is an example; with none it shows
// the kinds of thing.

const SHOWN = 3;
const either = (words: string[]) => words.join(" or ");
const first = (t: string) => t.charAt(0).toUpperCase() + t.slice(1);

// One box. icon is a component's type icon; alarm marks one that has an alarm
// open, in the error colour, with a dot and its words.
function Node(p: { title: string; full?: string; event: string; note?: string; icon?: string; alarm?: boolean; empty?: boolean; stacked?: boolean }): JSX.Element {
  return (
    <div
      class={[
        "relative flex w-full min-w-0 items-center gap-2 rounded-lg border bg-base-200 px-3 py-1.5 leading-snug",
        p.stacked ? "sm:flex-col sm:gap-1 sm:px-1.5 sm:text-center" : "",
        p.empty ? "border-dashed border-base-content/30 text-faint" : p.alarm ? "border-error" : "border-base-300",
      ]}
    >
      <Show when={p.alarm}>
        <span class="absolute -right-1.5 -top-1.5 size-3 rounded-full border-2 border-base-100 bg-error" role="img" aria-label="in alarm" />
      </Show>
      <Show when={p.icon}>
        {(i) => (
          <span class="flex-none text-muted">
            <Dynamic component={resolveIcon(i())} size={16} />
          </span>
        )}
      </Show>
      <span class="flex min-w-0 flex-col">
        <Show when={p.full && p.full !== p.title} fallback={<span class="break-words text-[13px] font-medium">{p.title}</span>}>
          <Tooltip as="span" tabIndex={0} class="break-words text-[13px] font-medium" content={p.full}>{p.title}</Tooltip>
        </Show>
        <Show when={p.event}>
          <span class="break-words text-[12px] text-muted">{p.event}</span>
        </Show>
        <Show when={p.note}>
          <span class="break-words text-[11px] italic text-faint">{p.note}</span>
        </Show>
      </span>
    </div>
  );
}

// An arrow head, pointing down on a wide screen into the box under it, and right
// on a narrow one into the box beside it.
const Head = (p: { class: string }) => <span aria-hidden="true" class={["absolute size-0 border-4 border-transparent", p.class]} />;
const Stem = () => (
  <span aria-hidden="true" class="relative h-4 w-0.5 bg-primary">
    <Head class="-bottom-1 -left-[3px] border-b-0 border-t-[6px] border-t-primary" />
  </span>
);

export default function CorrelationPicture(p: {
  draft: CorrelationDraft;
  events: readonly EventOption[];
  examples: readonly Example[];
  // Each component's type icon, by id, and each open alarm's words, by id.
  icons?: ReadonlyMap<string, string>;
  alarmWords?: ReadonlyMap<string, string>;
}): JSX.Element {
  const [at, setAt] = createSignal(0, { ownedWrite: true });
  const example = () => (p.examples.length ? p.examples[at() % p.examples.length] : undefined);
  const names = (part: Part) => either(linesOf(p.draft, part).map((l) => eventLabel(p.events, l.value)));
  const relation = () => either(chosen(p.draft).map((r) => r.label));
  const top = () => first(triggerWhere(p.draft) || (p.draft.type === "caused_by" ? "what sets it off" : "one event"));
  const bottom = () => first(followWhere(p.draft) || (p.draft.type === "caused_by" ? "what rolls up under it" : "the other event"));
  // The boxes under the top one stand for what follows: the names are in the
  // preview's list.
  const kids = () => example()?.kids.slice(0, SHOWN) ?? [];
  const more = () => Math.max(0, (example()?.kids.length ?? 0) - SHOWN);
  const branches = () => kids().length + (more() ? 1 : 0);
  const icon = (id: string) => p.icons?.get(id) ?? "box";

  return (
    <div class="flex flex-col items-center rounded-box border border-base-300 p-3" role="group" aria-label="Picture of the rule" data-testid="correlation-picture">
      <Show when={example()}>
        <div class="flex w-full items-center justify-between gap-2 pb-2">
          <span class="text-[12px] text-muted">Example{p.examples.length > 1 ? ` ${(at() % p.examples.length) + 1} of ${p.examples.length}` : ""}</span>
          <Show when={p.examples.length > 1}>
            <Button intent="quiet" size="xs" reads onClick={() => setAt(at() + 1)}>Next</Button>
          </Show>
        </div>
      </Show>
      <div class="flex max-w-full">
        <Show when={example()} fallback={<Node title={top()} event={names("trigger")} empty={!names("trigger")} />}>
          {(ex) => (
            <Node
              icon={icon(ex().id)}
              title={top()}
              full={ex().name}
              event={p.alarmWords?.get(ex().alarm) ?? names("trigger")}
              note={`such as ${entityLabel(ex())}`}
              alarm
            />
          )}
        </Show>
      </div>
      <span aria-hidden="true" class="h-3 w-0.5 bg-primary" />
      <span class={["rounded-full border px-3 py-0.5 text-[12px]", relation() ? "border-primary/60 bg-primary/10" : "border-dashed border-base-content/30 text-faint"]}>
        <Show when={relation()} fallback="Relationship">
          <span class="font-semibold">{relation()}</span> within {spoken(p.draft.timeLimit)}
        </Show>
      </span>
      <Show
        when={kids().length}
        fallback={
          <>
            <Stem />
            <div class="flex max-w-full pt-1">
              <Node title={bottom()} event={names("follow")} empty={!names("follow")} />
            </div>
          </>
        }
      >
        <span aria-hidden="true" class="h-3 w-0.5 bg-primary" />
        {/* On a narrow screen the line turns from the middle to the run beside the stack. */}
        <span aria-hidden="true" class="relative h-3 w-full sm:hidden">
          <span class="absolute left-1.5 right-[calc(50%-1px)] top-0 h-0.5 bg-primary" />
          <span class="absolute bottom-0 left-1.5 top-0 w-0.5 bg-primary" />
        </span>
        {/* One line that branches into every box: across them, or down the stack. */}
        <ul class="flex w-full flex-col sm:flex-row sm:justify-center">
          <For each={kids()} keyed={false}>
            {(k, i) => (
              <li class="relative flex min-w-0 pb-2 pl-5 sm:max-w-40 sm:flex-1 sm:px-1 sm:pb-0 sm:pt-4">
                <Branch first={i === 0} last={i === branches() - 1} />
                <Node stacked icon={icon(k().id)} title="Component" event={k().events.join(" and ")} alarm />
              </li>
            )}
          </For>
          <Show when={more()}>
            {(n) => (
              <li class="relative flex pb-2 pl-5 sm:flex-none sm:px-1 sm:pb-0 sm:pt-4">
                <Branch first={false} last />
                <div class="flex w-full items-center justify-center rounded-lg border border-base-300 px-2 py-1 text-[13px] font-semibold text-muted">+{n()}</div>
              </li>
            )}
          </Show>
        </ul>
      </Show>
      <Show when={names("follow") && followWhere(p.draft)}>
        <p class="pt-2 text-center text-[12px] text-muted">
          <span class="font-semibold text-base-content">{names("follow")}</span> on {followWhere(p.draft)}
        </p>
      </Show>
    </div>
  );
}

// A box's share of the line: its stretch of the run, and its arrow in.
function Branch(p: { first: boolean; last: boolean }): JSX.Element {
  return (
    <>
      {/* Across, on a wide screen. */}
      <span aria-hidden="true" class={["absolute top-0 hidden h-0.5 bg-primary sm:block", p.first ? "left-1/2" : "left-0", p.last ? "right-1/2" : "right-0"]} />
      <span aria-hidden="true" class="absolute left-1/2 top-0 -ml-px hidden h-4 w-0.5 bg-primary sm:block">
        <Head class="-bottom-1 -left-[3px] hidden border-b-0 border-t-[6px] border-t-primary sm:block" />
      </span>
      {/* Down the stack, on a narrow one. */}
      <span aria-hidden="true" class={["absolute left-1.5 top-0 w-0.5 bg-primary sm:hidden", p.last ? "bottom-1/2" : "bottom-0"]} />
      <span aria-hidden="true" class="absolute left-1.5 top-[calc(50%-0.25rem)] h-0.5 w-3 bg-primary sm:hidden">
        <Head class="-right-0.5 -top-[3px] border-r-0 border-l-[6px] border-l-primary sm:hidden" />
      </span>
    </>
  );
}

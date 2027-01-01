import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import { eventLabel, spoken, type EventOption } from "../lib/correlation_form";
import { chosen, followWhere, linesOf, triggerWhere, type Example, type Part } from "../lib/correlation_story";
import type { CorrelationDraft } from "../lib/correlation_rules";

// A correlation rule drawn (#3759): what sets it off on top, what follows
// below, the relationship between. With a preview that would roll something up
// it names those, and says it is an example; with none it shows the kinds of
// thing.

const SHOWN = 3;
const either = (words: string[]) => words.join(" or ");
const first = (t: string) => t.charAt(0).toUpperCase() + t.slice(1);

function Node(p: { title: string; event: string; note?: string; rolls?: boolean; empty?: boolean; wide?: boolean }): JSX.Element {
  return (
    <div
      class={[
        "flex min-w-0 flex-col rounded-lg border bg-base-200 px-2 py-1.5 text-center leading-snug",
        p.wide ? "max-w-full px-4" : "flex-1",
        p.empty ? "border-dashed border-base-content/30 text-faint" : "border-base-300",
        p.rolls ? "ring-1 ring-primary" : "",
      ]}
    >
      <span class="break-words text-[13px] font-medium">{p.title}</span>
      <Show when={p.event}>
        <span class="break-words text-[12px] text-muted">{p.event}</span>
      </Show>
      <Show when={p.note}>
        <span class="text-[11px] italic text-faint">{p.note}</span>
      </Show>
    </div>
  );
}

export default function CorrelationPicture(p: { draft: CorrelationDraft; events: readonly EventOption[]; examples: readonly Example[] }): JSX.Element {
  const [at, setAt] = createSignal(0, { ownedWrite: true });
  const example = () => (p.examples.length ? p.examples[at() % p.examples.length] : undefined);
  const names = (part: Part) => either(linesOf(p.draft, part).map((l) => eventLabel(p.events, l.value)));
  const relation = () => either(chosen(p.draft).map((r) => r.label));
  const top = () => first(triggerWhere(p.draft) || (p.draft.type === "caused_by" ? "what sets it off" : "one event"));
  const bottom = () => first(followWhere(p.draft) || (p.draft.type === "caused_by" ? "what rolls up under it" : "the other event"));
  const kids = () => example()?.kids.slice(0, SHOWN) ?? [];
  const more = () => Math.max(0, (example()?.kids.length ?? 0) - SHOWN);

  return (
    <div class="flex flex-col items-center gap-1.5 rounded-box border border-base-300 p-3" role="group" aria-label="Picture of the rule" data-testid="correlation-picture">
      <Show when={example()}>
        <div class="flex w-full items-center justify-between gap-2">
          <span class="text-[12px] text-muted">Example{p.examples.length > 1 ? ` ${(at() % p.examples.length) + 1} of ${p.examples.length}` : ""}</span>
          <Show when={p.examples.length > 1}>
            <Button intent="quiet" size="xs" reads onClick={() => setAt(at() + 1)}>Next</Button>
          </Show>
        </div>
      </Show>
      <Node
        wide
        title={top()}
        event={names("trigger")}
        note={example() ? `such as ${example()!.name}` : undefined}
        empty={!names("trigger")}
      />
      <span class="h-3 w-0.5 bg-primary/60" />
      <span class={["rounded-full border px-3 py-0.5 text-[12px]", relation() ? "border-primary/60 bg-primary/10" : "border-dashed border-base-content/30 text-faint"]}>
        <Show when={relation()} fallback="Relationship">
          <span class="font-semibold">{relation()}</span> within {spoken(p.draft.timeLimit)}
        </Show>
      </span>
      <span class="h-3 w-0.5 bg-primary/60" />
      <div class="flex w-full flex-col items-stretch justify-center gap-1.5 sm:flex-row">
        <Show when={kids().length} fallback={<Node wide title={bottom()} event={names("follow")} empty={!names("follow")} />}>
          <For each={kids()} keyed={false}>
            {(k) => <Node title={k().name} event="" rolls />}
          </For>
          <Show when={more()}>
            {(n) => <div class="flex flex-none items-center justify-center rounded-lg border border-base-300 px-2 text-[13px] font-semibold text-muted">+{n()}</div>}
          </Show>
        </Show>
      </div>
      <Show when={names("follow") && followWhere(p.draft)}>
        <p class="text-center text-[12px] text-muted">
          <span class="font-semibold text-base-content">{names("follow")}</span> on {followWhere(p.draft)}
        </p>
      </Show>
    </div>
  );
}

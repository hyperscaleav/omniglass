import { For, Show } from "solid-js";
import Eyebrow from "./Eyebrow";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";

// One system a component is part of, as the strip names it (#3803). A system
// the reader may open carries its address; one they may not is its name alone,
// as plain text with no link (ADR-3633).
export type StripSystem = { key: string; label: string; href?: string };

// The card chrome of the component strip, one class for the strip that holds a
// location and the strip that holds only systems.
export const STRIP_CLASS = "flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-box border border-base-300 bg-base-200 px-4 py-2.5 text-sm";

// StripSystems: the systems a component is part of, inside the strip at the top
// of its page, so one strip answers "where is it" and "what is it part of". A
// component in no system renders nothing at all, so a quiet state takes no space.
export default function StripSystems(props: { systems: StripSystem[] }) {
  return (
    <Show when={props.systems.length > 0}>
      <span data-testid="strip-systems" class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
        <Eyebrow label={props.systems.length > 1 ? "Systems" : "System"} hint="The systems this component is part of. Each links to the system's own page." />
        <For each={props.systems}>
          {(s, i) => (
            <>
            <Show when={i() > 0}><span aria-hidden="true" class="flex-none text-faint">·</span></Show>
            <Show when={s.href} fallback={<span class="min-w-0 max-w-[16rem] truncate font-medium">{s.label}</span>}>
              {(href) => (
                <Tooltip as="a" href={withBase(href())} class="min-w-0 max-w-[16rem] truncate font-medium hover:underline" content={s.label}>
                  {s.label}
                </Tooltip>
              )}
            </Show>
            </>
          )}
        </For>
      </span>
    </Show>
  );
}

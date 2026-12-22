import { For, Show } from "solid-js";
import Eyebrow from "./Eyebrow";
import HealthBadge from "./HealthBadge";
import SubjectIcon from "./SubjectIcon";
import SystemName from "./SystemName";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";

// One system a component is part of, as its strip draws a row (#3803). `href` is
// set only where the reader may open the system; a system they may not open is
// its name alone, as plain text with no link and no health (ADR-3633).
export type StripSystem = {
  key: string;
  label: string;
  // Where the system sits, when that says something its name does not (#2757).
  address?: string;
  href?: string;
  // The system's own health, read from the fleet view; unset when the reader may not open it.
  health?: string;
  // What this component fills in the system (a slot's label).
  slots: string[];
  primary: boolean;
};

// SystemsStrip: the systems a component is part of, one strip labelled with the
// plain noun like its siblings (Location, Component), a row for each system:
// its icon, its name, its health, the slot this component fills, and PRIMARY
// where the component is in more than one. A component in no system still shows
// the card, reading None, so a component's page has the same shape every time;
// while its memberships load the card is there and empty. A plain click on a name
// opens the system over this view (onOpen); a modified click or a middle click
// still follows the link.
export default function SystemsStrip(props: {
  systems: StripSystem[];
  // Systems this component is in that the reader may not read (its count less the rows shown).
  hidden?: number;
  // The memberships are still loading: the card holds its place and says nothing yet.
  loading?: boolean;
  onOpen?: (key: string) => void;
}) {
  const hidden = () => Math.max(0, props.hidden ?? 0);
  const total = () => props.systems.length + hidden();
  const open = (e: MouseEvent, s: StripSystem) => {
    if (!props.onOpen || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    props.onOpen(s.key);
  };
  return (
    <>
      <section data-testid="strip-systems" class="flex items-start gap-x-3 rounded-box border border-base-300 bg-base-200 px-4 py-2.5 text-sm">
        <Eyebrow
          class="flex-none pt-[3px]"
          label={total() > 1 ? "Systems" : "System"}
          hint="Each system this component is in. A name opens its system, and the badge names the slot this component fills there."
        />
        <Show when={props.systems.length > 0} fallback={
          <Show when={!props.loading} fallback={<span data-testid="strip-loading" class="min-h-5 flex-1" />}>
            {/* TODO(#3869): name hidden systems as plain text */}
            <span data-testid="strip-none" class="text-muted">{hidden() > 0 ? "Hidden from you" : "None"}</span>
          </Show>
        }>
        <ul class="flex min-w-0 flex-1 flex-col gap-1.5">
          <For each={props.systems}>
            {(s) => (
              <li data-testid="strip-system" class="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
                <span class="inline-flex min-w-0 max-w-full items-center gap-2">
                  <SubjectIcon kind="system" size={16} />
                  <Show when={s.href} fallback={<SystemName class="max-w-full font-medium" label={s.label} address={s.address} />}>
                    {(href) => (
                      <Tooltip as="a" href={withBase(href())} class="block min-w-0 max-w-full hover:underline" content={s.label} onClick={(e: MouseEvent) => open(e, s)}>
                        <SystemName class="max-w-full font-medium" label={s.label} address={s.address} />
                      </Tooltip>
                    )}
                  </Show>
                </span>
                <Show when={s.health}>
                  <HealthBadge health={s.health} size="sm" />
                </Show>
                <For each={s.slots}>
                  {(r) => <span class="badge badge-ghost badge-sm flex-none whitespace-nowrap">{r} slot</span>}
                </For>
                <Show when={s.primary && props.systems.length > 1}>
                  <span class="flex-none rounded-field border border-primary/40 px-1.5 py-0.5 text-[10px] uppercase tracking-wider text-primary">primary</span>
                </Show>
              </li>
            )}
          </For>
          <Show when={hidden() > 0}>
            {/* TODO(#3869): name hidden systems as plain text */}
            <li data-testid="strip-hidden" class="text-muted">{`and ${hidden()} more hidden from you`}</li>
          </Show>
        </ul>
        </Show>
      </section>
    </>
  );
}

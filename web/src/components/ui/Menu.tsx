import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Content, Group, GroupLabel, Item, Portal, Root, Separator, Trigger } from "@kobalte/core/dropdown-menu";
import type { Placement } from "./placement";
import { readOnlyReason } from "../../lib/read_only";

// Menu (#3061): a row's actions behind one button, over Kobalte's
// DropdownMenu (named exports, never the namespace). Kobalte owns the menu
// semantics: the trigger opens it on click, Enter, Space or ArrowDown; the
// arrow keys move between items (roving focus); Enter selects; Escape closes
// and focus returns to the trigger. The panel is portalled, so a card, the
// list's scroll box or a drawer never clips it.
//
// Items come in groups, each under a small eyebrow heading (Inspect, Act). An
// item either runs onSelect and closes the menu, or carries a detail: choosing
// it swaps the panel to that detail in place (still anchored to the trigger),
// with Back to the items. A heading names what the menu acts on. Groups and
// items the caller cannot take are simply not passed: the menu renders what
// it is given.
//
// An item changes something unless it says `reads` or only opens a detail: a
// read-only session greys it (#4252). The arrow keys still reach it, and it says
// why, but choosing it does nothing.
export type MenuItemDef = { label: string; onSelect?: () => void; detail?: JSX.Element; testid?: string; reads?: boolean };
export type MenuGroupDef = { label: string; items: MenuItemDef[] };

export const MENU_CLASS = "z-50 min-w-48 max-w-80 rounded-box border border-base-300 bg-base-100 p-1 text-sm shadow-2xl focus:outline-none";
const ITEM_CLASS = "flex cursor-pointer items-center rounded-field px-2 py-1.5 outline-none data-[highlighted]:bg-base-content/10";

export default function Menu(props: {
  label: string;
  heading?: string;
  groups: MenuGroupDef[];
  children: JSX.Element;
  class?: string;
  placement?: Placement;
  testid?: string;
  onOpenChange?: (open: boolean) => void;
}): JSX.Element {
  const [open, setOpen] = createSignal(false);
  const [detail, setDetail] = createSignal<MenuItemDef>();
  // The item that opened the detail, by group and label (a caller's groups
  // may be rebuilt on every read, so not by identity): Back hands the focus
  // back to it.
  let opener: string | undefined;
  // The swap unmounts the focused element, which drops the focus out of the
  // menu (the arrow keys then reach no item): the newly mounted Back, or the
  // opener on the way back, takes it once it is in the document.
  const focusOnMount = (el: HTMLElement) => queueMicrotask(() => el.focus());
  const change = (v: boolean) => {
    setOpen(v);
    if (!v) {
      setDetail(undefined);
      opener = undefined;
    }
    props.onOpenChange?.(v);
  };
  const why = (it: MenuItemDef) => (it.reads || it.detail ? undefined : readOnlyReason());
  const refused = () => props.groups.flatMap((g) => g.items).map(why).find(Boolean);
  const groups = () => props.groups.filter((g) => g.items.length > 0);
  return (
    <Root open={open()} onOpenChange={change} placement={props.placement ?? "bottom-end"} gutter={4}>
      <Trigger class={props.class} aria-label={props.label} data-testid={props.testid} onClick={(e: MouseEvent) => e.stopPropagation()}>
        {props.children}
      </Trigger>
      <Portal>
        <Content class={MENU_CLASS} data-testid="menu-panel">
          <Show when={props.heading}>
            <p class="truncate px-2 pt-1 pb-1.5 text-xs font-medium text-base-content/85">{props.heading}</p>
          </Show>
          <Show when={refused()}>{(reason) => <p class="px-2 pt-1 pb-1.5 text-xs text-muted">{reason()}</p>}</Show>
          <Show
            when={detail()}
            fallback={
              <For each={groups()}>
                {(g, i) => (
                  <>
                    <Show when={i() > 0}>
                      <Separator class="my-1 border-base-300" />
                    </Show>
                    <Group>
                      <GroupLabel class="px-2 pt-1 pb-0.5 text-[10.5px] font-semibold uppercase tracking-wide text-faint">{g.label}</GroupLabel>
                      <For each={g.items}>
                        {(it) => (
                          <Item
                            ref={(el: HTMLElement) => {
                              if (opener === `${g.label}/${it.label}`) {
                                opener = undefined;
                                focusOnMount(el);
                              }
                            }}
                            class={[ITEM_CLASS, { "text-faint": !!why(it) }]}
                            aria-disabled={why(it) ? "true" : undefined}
                            aria-description={why(it)}
                            data-testid={it.testid}
                            closeOnSelect={!it.detail && !why(it)}
                            onSelect={() => {
                              if (why(it)) return;
                              if (!it.detail) return it.onSelect?.();
                              opener = `${g.label}/${it.label}`;
                              setDetail(it);
                            }}
                          >
                            {it.label}
                            <Show when={it.detail}>
                              <span class="ml-auto pl-3 text-faint" aria-hidden="true">›</span>
                            </Show>
                          </Item>
                        )}
                      </For>
                    </Group>
                  </>
                )}
              </For>
            }
          >
            {(d) => (
              <div data-testid="menu-detail" class="flex flex-col gap-1.5 px-2 pb-1">
                <p class="text-[10.5px] font-semibold uppercase tracking-wide text-faint">{d().label}</p>
                <div class="text-xs text-base-content/85">{d().detail}</div>
                <Item ref={focusOnMount} class={`${ITEM_CLASS} -mx-2 text-muted`} closeOnSelect={false} onSelect={() => setDetail(undefined)}>
                  ‹ Back
                </Item>
              </div>
            )}
          </Show>
        </Content>
      </Portal>
    </Root>
  );
}

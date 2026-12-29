import { For, Show, createEffect, onCleanup } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Dynamic, Portal } from "@solidjs/web";
import { Ban, ChevronLeft, MoreHorizontal, Pencil, RotateCcw, Save, Trash, X } from "./icons";
import Button from "./Button";
import PanelFooter from "./PanelFooter";
import { OFFICIAL_NOTES } from "../lib/catalog";
import SaveError from "./SaveError";
import { createSlow, watchWrites, holdUnsaved } from "../lib/leave_guard";
import StillSaving from "./StillSaving";
import { type BladeController, type BladeDef, BladeEditContext, createEditSlot } from "../lib/blades";

// BladeStack: the Azure-style right-hand blade stack, lifted out of TreeList so
// the inventory tree AND the flat identity pages share one implementation. A row
// opens an ephemeral blade; drilling pushes another offset behind it; the covered
// blade dims and clicking it returns; Back pops the top, Close clears. Blades
// carry no URL of their own. Which kinds can appear and what each renders is the
// registry's job (kind -> { Title, Body, headerExtra }); the controller owns the
// stack state (see lib/blades). The stack holds cross-entity { kind, id } refs, so
// a user blade can carry a group blade drilled over it and vice versa.
export default function BladeStack(props: {
  controller: BladeController;
  registry: Record<string, BladeDef>;
}): JSX.Element {
  const stack = () => props.controller.stack();
  const top = () => stack().length - 1;

  // Trap Tab within the top blade so focus cannot wander to the covered page.
  const trapTab = (e: KeyboardEvent, el: HTMLElement) => {
    if (e.key !== "Tab") return;
    const items = [...el.querySelectorAll<HTMLElement>('a[href],button:not([disabled]),input,select,textarea,[tabindex]:not([tabindex="-1"])')].filter((x) => x.offsetParent !== null);
    if (!items.length) return;
    const first = items[0];
    const last = items[items.length - 1];
    const active = document.activeElement;
    if (e.shiftKey && (active === first || active === el)) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && active === last) {
      e.preventDefault();
      first.focus();
    }
  };

  // Escape pops the top blade.
  const onKey = (e: KeyboardEvent) => {
    // Escape inside a dialog over the stack (a confirm, a drawer) is that one's.
    const over = e.target instanceof Element && e.target.closest("[role=dialog]:not([data-blade]), [role=alertdialog]");
    if (e.key === "Escape" && stack().length && !over) {
      e.stopPropagation();
      props.controller.dismiss("pop");
    }
  };
  window.addEventListener("keydown", onKey);
  onCleanup(() => window.removeEventListener("keydown", onKey));

  // The shell root (App.tsx marks it data-app-shell) is inert while any blade is
  // open: the Tab trap, the accessibility tree and pointer hit-testing then agree
  // that the top blade is the only live surface. The blades, the toasts and the
  // palette portal to the body, outside that root, so they stay live. The Tab trap
  // below stays as the fallback for a browser without `inert`.
  const setShellInert = (on: boolean) =>
    document.querySelector("[data-app-shell]")?.toggleAttribute("inert", on);
  createEffect(() => stack().length > 0, (on) => {
    setShellInert(on);
    // A deep-linked blade opens while the page is still mounting, before the
    // shell is in the document; apply again once it is.
    if (on) queueMicrotask(() => stack().length > 0 && setShellInert(true));
  });
  onCleanup(() => setShellInert(false));

  // Focus management: when the stack opens, remember the focused element and move
  // focus into the top blade; when it closes, restore focus to that element.
  let priorFocus: HTMLElement | null = null;
  let wasOpen = false;
  createEffect(() => stack().length > 0, (open) => {
    if (open && !wasOpen) priorFocus = document.activeElement as HTMLElement | null;
    else if (!open && wasOpen) {
      const el = priorFocus;
      priorFocus = null;
      queueMicrotask(() => el?.focus?.());
    }
    wasOpen = open;
    if (open) {
      queueMicrotask(() => {
        const els = document.querySelectorAll<HTMLElement>("aside[data-blade]");
        els[els.length - 1]?.focus();
      });
    }
  });

  // Portaled to body: `fixed` inside the page tree resolves against any
  // transformed ancestor, and the page shell's fade-in animation leaves a
  // filled transform behind, so a scrolled page would carry the stack
  // off-screen with it (the portal-to-escape rule every overlay follows).
  return (
    <Show when={stack().length}>
      <Portal>
      <div class="fixed inset-0 z-60 bg-black/45" onClick={() => props.controller.dismiss("close")} />
      <For each={stack()}>
        {(ref, i) => {
          const def = () => props.registry[ref.kind];
          const isTop = () => i() === top();
          const titleId = `blade-title-${ref.kind}-${ref.id}`;
          // The blade's read/edit/save slot: the header renders the pencil (read) or
          // Save / Cancel (edit); the body reads it to switch its sections. Provided
          // via context so the header chrome and the body share one editing state.
          const edit = createEditSlot();
          const busy = () => !!edit.primary()?.busy?.();
          const busySlow = createSlow(busy);
          const writes = watchWrites(busy);
          const waiting = () => edit.slow() || busySlow();
          // The edit slot reports its own late answer; a create form cannot.
          const unsaved = {
            dirty: edit.dirty,
            saving: () => edit.saving() || busy(),
            slow: waiting,
            left: () => busySlow() && writes.tell(),
          };
          onCleanup(props.controller.hold(ref, unsaved));
          onCleanup(holdUnsaved({ ...unsaved, modal: true }));
          // The lock, split per footer side. A string reason locks both sides
          // (the official row) and overrides every live slot; an object locks
          // only the sides it names, each with its own reason.
          const lockAll = () => {
            const l = edit.locked();
            return typeof l === "string" ? l : null;
          };
          const editLock = () => {
            const l = edit.locked();
            return typeof l === "string" ? l : (l?.edit ?? null);
          };
          const deleteLock = () => {
            const l = edit.locked();
            return typeof l === "string" ? l : (l?.delete ?? null);
          };
          // Composition guard: `locked` is a detail-blade binding and must not
          // ride beside `primary` (a create blade under a lock renders a dead
          // form; the guard in lib/blades documents the constraint). Warn once
          // per blade, dev builds only.
          if (import.meta.env.DEV) {
            let warned = false;
            createEffect(
              () => !warned && !!edit.primary() && (editLock() != null || deleteLock() != null),
              (conflict) => {
              if (!conflict) return;
              warned = true;
              console.warn(
                `BladeStack: blade ${ref.kind}:${ref.id} binds primary and a non-null locked together; ` +
                  "locked is for detail blades only and leaves the primary create form dead. Bind one or the other.",
              );
              },
            );
          }
          return (
            <Show when={def()}>
              {(d) => (
                <BladeEditContext value={edit}>
                  <aside
                    ref={writes.watch}
                    data-blade
                    tabindex={-1}
                    role="dialog"
                    aria-modal={isTop() ? "true" : undefined}
                    aria-labelledby={titleId}
                    class={["fixed inset-y-0 flex w-full flex-col border-l border-base-300 bg-base-100 shadow-2xl outline-none", { "max-w-md": d().width !== "wide", "max-w-[45rem]": d().width === "wide" }]}
                    data-blade-width={d().width ?? "narrow"}
                    style={{ right: `${(top() - i()) * 40}px`, "z-index": 61 + i() }}
                    onKeyDown={(e) => isTop() && trapTab(e, e.currentTarget)}
                  >
                    <header class="flex items-center justify-between gap-3 border-b border-base-300 px-4 py-3">
                      <div class="flex min-w-0 items-center gap-2">
                        <Show when={i()}>
                          <Button reads square icon={ChevronLeft} title="Back" label="Back" onClick={() => props.controller.dismiss("pop")} />
                        </Show>
                        <div id={titleId} class="min-w-0 truncate text-sm font-semibold">
                          <Dynamic component={d().Title} id={ref.id} />
                        </div>
                      </div>
                      <div class="flex flex-none items-center gap-1">
                        <Show when={d().headerExtra}>
                          <Dynamic component={d().headerExtra!} id={ref.id} />
                        </Show>
                        <Button reads square icon={X} title="Close" label="Close" onClick={() => props.controller.dismiss("close")} />
                      </div>
                    </header>
                    {/* A covered blade's body is out of reach (inert, and out of
                        the accessibility tree) until it is returned to, so two
                        stacked detail bodies never offer two of every tab.
                        The body is held still while a save is on its way too: what
                        was changed then would not be in it, and the form would close
                        on it as saved (#4192). */}
                    <div
                      ref={edit.watch}
                      class={["flex-1 overflow-auto p-5", { "pointer-events-none opacity-55": !isTop() }]}
                      inert={isTop() && !edit.saving() ? undefined : true}
                      aria-hidden={isTop() ? undefined : "true"}
                    >
                      <Dynamic component={d().Body} id={ref.id} />
                    </div>
                    {/* The action bar: the entity's actions, not the blade's chrome.
                        Destructive (Delete / Disable) sits left and is always available;
                        secondary actions fold into a kebab; Edit / Save / Cancel is the
                        right cluster. Rendered only when the body registers an action, so
                        a read-only blade (a role) has no bar. Each side honors its own
                        lock: a side with a lock reason (an official row)
                        renders its button greyed in its usual spot with the
                        reason riding a tooltip, while the other side keeps its live
                        binding; a string lock reasons both sides at once and overrides
                        the kebab and primary slots too. The tooltip sits on a focusable
                        wrapper span (a disabled button swallows the pointer events
                        daisyUI's tooltip listens for, and can never take focus), which
                        carries the reason as aria-label for AT; app.css reveals the
                        tooltip when the wrapper itself is focus-visible, the keyboard
                        path. */}
                    <Show when={edit.editable() || !!edit.destructive() || edit.secondary().length > 0 || !!edit.primary() || editLock() != null || deleteLock() != null || waiting()}>
                      <PanelFooter dimmed={!isTop()} notice={<><SaveError slot={edit} /><StillSaving when={waiting()} /></>}>
                        <Show
                          when={!lockAll() && deleteLock()}
                          fallback={
                            <Show
                              when={!lockAll() && edit.destructive()}
                              fallback={
                                <Show when={lockAll() ?? (OFFICIAL_NOTES.has(deleteLock() ?? "") ? deleteLock() : null)}>
                                  {(reason) => <FooterNote reason={reason()} />}
                                </Show>
                              }
                            >
                              {(dst) => (
                                <Button
                                  intent={dst().tone === "warn" ? "warn" : dst().tone === "ok" ? "ok" : "danger"}
                                  icon={dst().tone === "warn" ? Ban : dst().tone === "ok" ? RotateCcw : Trash}
                                  onClick={() => dst().onClick()}
                                >
                                  {dst().label}
                                </Button>
                              )}
                            </Show>
                          }
                        >
                          {(reason) => (
                            <Show
                              when={!OFFICIAL_NOTES.has(reason())}
                              fallback={<FooterNote reason={reason()} />}
                            >
                              <span class="tooltip tooltip-right" data-tip={reason()} aria-label={reason()} tabindex={0}>
                                <Button reads intent="danger" icon={Trash} label="Delete" disabled>Delete</Button>
                              </span>
                            </Show>
                          )}
                        </Show>
                        <div class="ml-auto flex items-center gap-2">
                          <Show when={!lockAll()}>
                            <Show when={!edit.editing() && edit.secondary().length > 0}>
                              <div class="dropdown dropdown-top dropdown-end">
                                <Button reads square icon={MoreHorizontal} label="More actions" tabindex={0} />
                                <ul tabindex={0} class="dropdown-content menu z-50 mb-1.5 w-48 rounded-box border border-base-300 bg-base-100 p-1.5 shadow-2xl">
                                  <For each={edit.secondary()}>{(s) => <li><Button reads={s.reads} intent="bare" class={`flex items-center gap-2.5 ${s.tone === "danger" ? "text-error" : ""}`} onClick={() => s.onClick()}>{s.icon}{s.label}</Button></li>}</For>
                                </ul>
                              </div>
                            </Show>
                            <Show when={!edit.editing() && edit.primary()}>
                              {(pr) => (
                                <Button
                                  reads={pr().reads}
                                  intent="action"
                                  onClick={() => pr().onClick()}
                                  loading={pr().busy?.()}
                                  disabled={pr().disabled?.()}
                                >
                                  {pr().icon}{pr().label}
                                </Button>
                              )}
                            </Show>
                          </Show>
                          <Show
                            when={!lockAll() && editLock()}
                            fallback={
                              <Show when={!lockAll() && edit.editable()}>
                                <Show
                                  when={edit.editing()}
                                  fallback={<Button intent="action" icon={Pencil} label="Edit" onClick={() => edit.begin()}>Edit</Button>}
                                >
                                  <Button reads icon={X} onClick={() => edit.cancel()} disabled={edit.saving() && !edit.slow()}>Cancel</Button>
                                  <Button intent="action" icon={Save} onClick={() => { edit.save().catch(() => { /* the slot keeps the reason; SaveError shows it in this footer */ }); }} loading={edit.saving()} disabled={!edit.valid()}>Save</Button>
                                </Show>
                              </Show>
                            }
                          >
                            {(reason) => (
                              <span class="tooltip tooltip-left" data-tip={reason()} aria-label={reason()} tabindex={0}>
                                <Button reads intent="action" icon={Pencil} label="Edit" disabled>Edit</Button>
                              </span>
                            )}
                          </Show>
                        </div>
                      </PanelFooter>
                    </Show>
                    {/* Clicking a covered blade returns to it: push its own ref, which
                        truncates-to-existing and folds the stack back to this depth. */}
                    <Show when={!isTop()}>
                      <div class="absolute inset-0 cursor-pointer" onClick={() => props.controller.dismiss(ref)} />
                    </Show>
                  </aside>
                </BladeEditContext>
              )}
            </Show>
          );
        }}
      </For>
      </Portal>
    </Show>
  );
}

// FooterNote is the footer's one word for a locked row: a single quiet note at
// the left in place of a greyed button that can never be used. A shipped row's
// sentence reads as its short note (OFFICIAL_NOTES); any other reason reads as
// itself. The full reason rides the tooltip and the accessible name, on a
// focusable wrapper like the buttons it replaces, so the keyboard path to the
// reason survives.
function FooterNote(props: { reason: string }): JSX.Element {
  const text = () => OFFICIAL_NOTES.get(props.reason) ?? props.reason;
  return (
    <span
      class="tooltip tooltip-right text-sm text-muted"
      data-testid="footer-note"
      data-tip={props.reason}
      aria-label={props.reason}
      tabindex={0}
    >
      {text()}
    </span>
  );
}

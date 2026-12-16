import { For, Show, createEffect, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { SlotOverrideInputBody } from "../api/api.gen";
import { describeError } from "../lib/format";
import { OVERRIDE_FIELDS, overrideBody, overrideSlot, overrideValue, type EffectiveSlot, type OverrideField } from "../lib/system_slots";
import Button from "./Button";
import { IMPACT_OPTIONS } from "./SlotEditor";
import { Check, Pencil, RotateCcw, X } from "./icons";

// SlotOverrides is what one slot asks for on this system (#3645): its impact,
// quorum and expected input. Each is the standard's until it is overridden
// here, is marked while it is, with the standard's value beside it, and goes
// back to the standard's on its own. It follows RuleFields, the override editor
// for rules: a pencil sets one value, a write lands at once, and the way back
// is offered only where there is an override. Opening a value puts focus in its
// control, and closing it puts focus back on the pencil.
//
// With no control to offer, the values read as one short line. A slot declared
// on this system has no standard behind it, so it offers no new override: its
// own declaration is what to edit. One it already has (the API takes them) is
// still shown, with the declared value, and can be withdrawn.
export default function SlotOverrides(p: {
  system: string;
  slot: EffectiveSlot;
  canUpdate: boolean;
  onWritten: () => Promise<unknown>;
}): JSX.Element {
  const [editing, setEditing] = createSignal<OverrideField | null>(null);
  const [draft, setDraft] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  // Leaving edit mode drops what was typed, as it does for a slot's own edit.
  createEffect(() => p.canUpdate, (can) => {
    if (can) return;
    setEditing(null);
    setErr(null);
  });

  const at = (k: OverrideField) => overrideValue(p.slot, k);
  const canSet = () => p.canUpdate && p.slot.from_standard;
  // An expected input is about a component on screen, and most slots have none:
  // it is listed where one is set, or where one can be.
  const shown = (k: OverrideField) => k !== "expected_input" || !!at(k).value || at(k).overridden || (canSet() && p.slot.holds === "components");
  const canWithdraw = (k: OverrideField) => p.canUpdate && at(k).overridden;
  // Whose value an override stands over: the standard's, or this system's own
  // declaration.
  const declaredBy = () => (p.slot.from_standard ? "standard" : "declared");
  const withdrawName = (title: string) => (p.slot.from_standard ? `Use the standard's ${title}` : `Use the declared ${title}`);
  const fields = () => OVERRIDE_FIELDS.filter((f) => shown(f.key));

  // The pencil is drawn again when the form closes, so it is found by its name
  // once it is back on the page. A slot that offers none keeps the focus where
  // the browser leaves it.
  let list: HTMLUListElement | undefined;
  const pencilName = (title: string) => `Override ${title} for ${p.slot.name}`;
  const focusPencil = (k: OverrideField) => {
    const name = pencilName(OVERRIDE_FIELDS.find((f) => f.key === k)!.title);
    setTimeout(() => {
      // A person who moved elsewhere while the save landed keeps their place.
      const at = document.activeElement;
      if (at && at !== document.body && !list?.contains(at)) return;
      list?.querySelector<HTMLElement>(`button[aria-label="${CSS.escape(name)}"]`)?.focus();
    }, 0);
  };

  async function send(k: OverrideField, body: SlotOverrideInputBody) {
    setBusy(true);
    setErr(null);
    try {
      await overrideSlot(p.system, p.slot.name, body);
      setEditing(null);
      await p.onWritten();
    } catch (e) {
      setErr(describeError(e));
      return;
    } finally {
      setBusy(false);
    }
    focusPencil(k);
  }
  const begin = (k: OverrideField) => {
    setErr(null);
    setDraft(at(k).value);
    setEditing(k);
  };
  const save = (k: OverrideField) => {
    const body = overrideBody(k, draft(), p.slot.capacity);
    if (typeof body === "string") { setErr(body); return; }
    void send(k, body);
  };
  const close = (k: OverrideField) => {
    setEditing(null);
    setErr(null);
    focusPencil(k);
  };
  const focusOnMount = (el: HTMLElement) => queueMicrotask(() => el.focus());
  // Enter in a text field saves it. On the impact list Enter is the browser's:
  // it opens or picks.
  const onEnter = (k: OverrideField) => (e: KeyboardEvent) => {
    if (e.key !== "Enter") return;
    e.preventDefault();
    save(k);
  };
  // On the form as a whole, so Escape works from Save and Cancel as well.
  const onEscape = (k: OverrideField) => (e: KeyboardEvent) => {
    if (e.key !== "Escape" || editing() !== k) return;
    // Not the blade's Escape too, which would close the whole page.
    e.stopPropagation();
    close(k);
  };

  const Control = (q: { k: OverrideField; title: string }) => (
    <Show
      when={q.k === "impact"}
      fallback={
        <input
          class={`input input-bordered input-xs ${q.k === "quorum" ? "w-16 tnum" : "w-32 font-data"}`}
          type={q.k === "quorum" ? "number" : "text"}
          aria-label={`${q.title} for ${p.slot.name}`}
          placeholder={q.k === "quorum" ? undefined : "hdmi1"}
          value={draft()}
          onInput={(e) => setDraft(e.currentTarget.value)}
          ref={focusOnMount}
          onKeyDown={onEnter(q.k)}
        />
      }
    >
      <select ref={focusOnMount} class="select select-bordered select-xs w-28" aria-label={`${q.title} for ${p.slot.name}`} value={draft()} onChange={(e) => setDraft(e.currentTarget.value)}>
        <For each={IMPACT_OPTIONS}>{(o) => <option value={o.value}>{o.label}</option>}</For>
      </select>
    </Show>
  );

  return (
    <div class="flex flex-col gap-1.5">
      <ul ref={list} class={canSet() ? "flex flex-col" : "flex flex-wrap items-center gap-x-5 gap-y-1"}>
        <For each={fields()} keyed={(f) => f.key}>
          {(f) => (
            <li data-testid={`slot-${f().key}`} onKeyDown={(e) => onEscape(f().key)(e)} class="flex min-h-7 flex-wrap items-center gap-x-2 gap-y-1 text-[12px]">
              <span class={`text-[10.5px] uppercase tracking-wide text-faint ${canSet() ? "w-28 shrink-0" : ""}`}>{f().title}</span>
              <Show
                when={canSet() && editing() === f().key}
                fallback={
                  <>
                    <Show when={at(f().key).value} fallback={<span class="text-faint">none set</span>}>
                      <span class="font-data text-base-content/80">{at(f().key).value}</span>
                    </Show>
                    <Show when={at(f().key).overridden}>
                      <span class="badge badge-sm badge-soft badge-info whitespace-nowrap">overridden here</span>
                      <span class="text-[11px] text-muted">{declaredBy()}: {at(f().key).declared || "none set"}</span>
                    </Show>
                    <Show when={canSet() || canWithdraw(f().key)}>
                      <span class="flex items-center gap-1">
                        <Show when={canSet()}>
                          <Button square size="xs" icon={Pencil} label={pencilName(f().title)} title={`Set ${f().title.toLowerCase()} for this system`} disabled={busy()} onClick={() => begin(f().key)} />
                        </Show>
                        <Show when={canWithdraw(f().key)}>
                          <Button
                            square
                            size="xs"
                            icon={RotateCcw}
                            label={`${withdrawName(f().title)} for ${p.slot.name}`}
                            title={withdrawName("value")}
                            disabled={busy()}
                            onClick={() => void send(f().key, { withdraw: [f().key] })}
                          />
                        </Show>
                      </span>
                    </Show>
                  </>
                }
              >
                <Control k={f().key} title={f().title} />
                <Button square size="xs" intent="action" icon={Check} label={`Save ${f().title} for ${p.slot.name}`} title="Save" loading={busy()} onClick={() => save(f().key)} />
                <Button square size="xs" icon={X} label={`Cancel ${f().title} for ${p.slot.name}`} title="Cancel" onClick={() => close(f().key)} />
                <span class="text-[11px] text-muted">{declaredBy()}: {at(f().key).declared || "none set"}</span>
              </Show>
            </li>
          )}
        </For>
      </ul>
      <Show when={err()}>{(m) => <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{m()}</span></div>}</Show>
    </div>
  );
}

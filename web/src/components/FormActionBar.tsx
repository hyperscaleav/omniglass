import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Trash, X } from "./icons";
import Button from "./Button";
import FormProblems from "./FormProblems";
import PanelFooter from "./PanelFooter";
import { type FormActions, type FormBinding } from "../lib/formactions";

// FormActionBar draws a form slot's binding (lib/formactions): the destructive
// action at the left, then Cancel, the quiet secondary and the submit at the
// right. The Drawer draws it pinned (through PanelFooter, the one pinned rail);
// a full-page create form draws it inline, the unpinned `border-t pt-4` row the
// page forms already use, for a body that binds rather than draws (#1329: the
// create page's "From a template" face). Either way the body writes no buttons.
export default function FormActionBar(props: {
  actions: FormActions;
  inline?: boolean;
  // Set once a save has gone unanswered (#4180): Cancel stays usable, and
  // closes the panel this way.
  onLeaveSlow?: () => void;
}): JSX.Element {
  return (
    <Show when={props.actions.binding()}>
      {(b) => (
        <Show when={props.inline || drawn(b())} fallback={null}>
        <Show when={props.inline} fallback={<PanelFooter notice={<Missing actions={props.actions} b={b()} />}><Buttons actions={props.actions} b={b()} onLeaveSlow={props.onLeaveSlow} /></PanelFooter>}>
          <div class="flex flex-col gap-3">
            <Missing actions={props.actions} b={b()} />
            <div class="flex items-center gap-2 border-t border-base-300 pt-4"><Buttons actions={props.actions} b={b()} /></div>
          </div>
        </Show>
        </Show>
      )}
    </Show>
  );
}

// Whether the binding has any button to draw: a panel whose reader may do none
// of its actions gets no empty rail (#3739).
const drawn = (b: FormBinding) =>
  !!(b.submit || b.cancel || b.destructive?.() || b.secondary?.() || b.destructives?.().length || b.secondaries?.().length);

// What a submit attempt found missing, named beside the actions (#2440).
function Missing(props: { actions: FormActions; b: FormBinding }): JSX.Element {
  return (
    <Show when={props.b.problems && props.actions.attempted()}>
      <FormProblems action={props.b.problemsAction ?? "submit"} problems={props.b.problems!()} onFocus={(k) => props.b.focusField?.(k)} />
    </Show>
  );
}

function Buttons(props: { actions: FormActions; b: FormBinding; onLeaveSlow?: () => void }): JSX.Element {
  const b = () => props.b;
  return (
    <>
      <Show when={b().destructive?.()}>
        {(d) => (
          <Button reads={d().reads} intent="danger" icon={d().icon ?? Trash} label={d().ariaLabel} onClick={() => d().onClick()} disabled={d().disabled || b().busy?.()}>
            {d().label}
          </Button>
        )}
      </Show>
      <For each={b().destructives?.() ?? []}>
        {(d) => (
          <Button reads={d.reads} intent="danger" icon={d.icon ?? Trash} label={d.ariaLabel} onClick={() => d.onClick()} disabled={d.disabled || b().busy?.()}>
            {d.label}
          </Button>
        )}
      </For>
      <div class="ml-auto flex flex-wrap items-center justify-end gap-2">
        <For each={b().secondaries?.() ?? []}>
          {(s) => (
            <Button reads={s.reads} icon={s.icon} label={s.ariaLabel} onClick={() => s.onClick()} disabled={s.disabled || b().busy?.()}>
              {s.label}
            </Button>
          )}
        </For>
        <Show when={b().cancel}>
          {(c) => (
            <Button reads icon={X} onClick={() => (props.onLeaveSlow ?? c())()} disabled={b().busy?.() && !props.onLeaveSlow}>
              {b().cancelLabel ?? "Cancel"}
            </Button>
          )}
        </Show>
        <Show when={b().secondary?.()}>
          {(s) => (
            <Button reads={s().reads} icon={s().icon} onClick={() => s().onClick()} disabled={s().disabled || b().busy?.()}>
              {s().label}
            </Button>
          )}
        </Show>
        <Show when={b().submit}>
          {(_submit) => (
            <Button reads={b().reads} intent="action" icon={b().submitIcon} onClick={() => props.actions.trigger()} loading={b().busy?.()} disabled={b().disabled?.()}>
              {b().submitLabel}
            </Button>
          )}
        </Show>
      </div>
    </>
  );
}

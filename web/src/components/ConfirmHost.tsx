import { For, Show, createEffect, createSignal, onCleanup } from "solid-js";
import { render } from "@solidjs/web";
import { revalidate } from "@solidjs/router";
import type { DeleteBlocker } from "../api/api.gen";
import ConfirmDialog from "./ui/ConfirmDialog";
import Button from "./Button";
import { Trash } from "./icons";
import { type Warning, blockerHref, claimConfirmHost, pendingConfirm, refusalOf } from "../lib/confirm_store";
import { describeError } from "../lib/format";
import { deleteComponent, previewDeleteComponent } from "../lib/components";
import { WARNING_UNKNOWN, historyWarning } from "../lib/delete_warning";
import { deleteSystem } from "../lib/systems";
import { deleteLocation } from "../lib/locations";
import { deleteEndpoint } from "../lib/endpoints";

// ConfirmHost draws the console's one destructive confirm (#2463): whatever
// lib/confirm has open, in the one ConfirmDialog. AppRoot mounts it under the
// router, so a blocker's link navigates in place; lib/confirm self-mounts a
// bare one (no router, no query cache) where none is mounted.
//
// A request with run is acted on here. While it runs the dialog holds; a
// failure keeps it open with the reason; a refused delete that names its
// blockers lists them, each a link to its own page and a two-step Delete of
// its own, so clearing the way and retrying never leaves the dialog. Nothing
// here cascades: each blocker goes by its own kind's delete, under its own
// permission, and may itself be refused (its reason shows on its row).

const KIND_LABEL: Record<DeleteBlocker["kind"], string> = {
  component: "Component",
  endpoint: "Endpoint",
  system: "System",
  location: "Location",
};

// removeBlocker deletes one blocker by its own kind's route, addressed by uuid.
export function removeBlocker(b: Pick<DeleteBlocker, "kind" | "id">): Promise<void> {
  switch (b.kind) {
    case "component":
      return deleteComponent(b.id);
    case "system":
      return deleteSystem(b.id);
    case "location":
      return deleteLocation(b.id);
    case "endpoint":
      return deleteEndpoint(b.id);
  }
}

// createWarning asks once what else an act costs (#3820), and says it is asking
// until the answer is in. A failed ask says so rather than nothing. ask
// starts over, so a late answer to an earlier question is dropped.
function createWarning() {
  const [said, setSaid] = createSignal<Warning | null>(null);
  const [asking, setAsking] = createSignal(false);
  let turn = 0;
  const ask = (question?: () => Promise<Warning | null>) => {
    const mine = ++turn;
    setSaid(null);
    setAsking(!!question);
    if (!question) return;
    const answered = (w: Warning | null) => {
      if (mine !== turn) return;
      setSaid(w);
      setAsking(false);
    };
    question().then(answered, () => answered(WARNING_UNKNOWN));
  };
  return { text: () => said()?.text ?? null, refused: () => said()?.refused === true, asking, ask };
}

// WarningNote is that warning as the dialog shows it: nothing at all when there
// is nothing to say.
function WarningNote(props: { text: string | null; asking: boolean }) {
  return (
    <Show when={props.text} fallback={<Show when={props.asking}><p role="status" class="mt-3 text-sm text-muted">Checking what goes with it...</p></Show>}>
      <p role="status" data-testid="delete-warning" class="mt-3 rounded-box border border-warning/40 bg-warning/10 px-3 py-2 text-sm">
        {props.text}
      </p>
    </Show>
  );
}

export default function ConfirmHost(props: { navigate?: (href: string) => void }) {
  if (props.navigate) onCleanup(claimConfirmHost());
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);
  const [blockers, setBlockers] = createSignal<DeleteBlocker[]>([]);
  const [hidden, setHidden] = createSignal(0);
  const [refused, setRefused] = createSignal(false);
  const warning = createWarning();

  // A new request starts clean.
  createEffect(pendingConfirm, (req) => {
    warning.ask(req?.warning);
    setBusy(false);
    setError(null);
    setBlockers([]);
    setHidden(0);
    setRefused(false);
  });

  // Not while the act is in flight: Escape mid-delete would answer "no" to a
  // delete that then lands, and the page would never take its way out.
  const close = () => {
    if (!busy()) pendingConfirm()?.resolve(false);
  };

  const act = async () => {
    const req = pendingConfirm();
    if (!req) return;
    if (!req.run) return req.resolve(true);
    setBusy(true);
    setError(null);
    try {
      await req.run();
      req.resolve(true);
    } catch (e) {
      const r = refusalOf(e);
      setRefused(!!r);
      setBlockers(r?.blockers ?? []);
      setHidden(r?.hidden ?? 0);
      setError(describeError(e));
    } finally {
      setBusy(false);
    }
  };

  const follow = (e: MouseEvent, href: string) => {
    if (!props.navigate) return;
    e.preventDefault();
    close();
    props.navigate(href);
  };

  const removed = (b: DeleteBlocker) => {
    setBlockers((xs) => xs.filter((x) => x.id !== b.id));
    void revalidate();
  };

  return (
    <ConfirmDialog
      open={!!pendingConfirm()}
      onClose={close}
      title={pendingConfirm()?.title ?? ""}
      confirmLabel={pendingConfirm()?.confirmLabel ?? "Confirm"}
      confirmIcon={pendingConfirm()?.tone === "danger" ? Trash : undefined}
      tone={pendingConfirm()?.tone ?? "action"}
      onConfirm={() => void act()}
      reads={pendingConfirm()?.reads}
      busy={busy()}
      disabled={warning.asking()}
      withheld={warning.refused()}
      // A refusal that names its blockers reads as the list below, the
      // server's sentence its lede; any other failure is the rail's alert.
      error={refused() ? null : error()}
    >
      <Show when={!warning.refused() && pendingConfirm()?.body}>
        <p class="text-sm">{pendingConfirm()?.body}</p>
      </Show>
      <WarningNote text={warning.text()} asking={warning.asking()} />
      <Show when={refused()}>
        <section class="mt-4" aria-label="In the way" data-testid="delete-blockers">
          <h3 class="mb-1 text-xs font-semibold uppercase tracking-wide text-muted">In the way</h3>
          {/* The server's sentence describes the refusal as it was; once the
              list is cleared it would mislead, so it goes with the last row. */}
          <Show when={blockers().length > 0 || hidden() > 0}>
            <p role="status" class="mb-2 text-sm text-base-content/70">{error()}</p>
          </Show>
          <Show
            when={blockers().length > 0 || hidden() > 0}
            fallback={<p class="text-sm text-base-content/70">Nothing left in the way. Try again.</p>}
          >
            <ul class="divide-y divide-base-300 rounded-box border border-base-300">
              <For each={blockers()}>
                {(b) => <BlockerRow blocker={b} follow={follow} onRemoved={() => removed(b)} />}
              </For>
              <Show when={hidden() > 0}>
                <li class="px-3 py-2 text-sm text-base-content/70">
                  {hidden() === 1 ? "1 more" : `${hidden()} more`} you cannot see from here. Someone who can will have to clear{" "}
                  {hidden() === 1 ? "it" : "them"}.
                </li>
              </Show>
            </ul>
          </Show>
        </section>
      </Show>
    </ConfirmDialog>
  );
}

function BlockerRow(props: { blocker: DeleteBlocker; follow: (e: MouseEvent, href: string) => void; onRemoved: () => void }) {
  const [armed, setArmed] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const warning = createWarning();
  const href = () => blockerHref(props.blocker);
  // A component in the way may keep other components' history too: arming its
  // delete asks, as the dialog does for its own.
  const arm = () => {
    setArmed(true);
    const b = props.blocker;
    warning.ask(b.kind === "component" ? async () => historyWarning(await previewDeleteComponent(b.id), "component") : undefined);
  };
  const keep = () => {
    setArmed(false);
    warning.ask();
  };
  const remove = async () => {
    setBusy(true);
    setErr(null);
    try {
      await removeBlocker(props.blocker);
      props.onRemoved();
    } catch (e) {
      setErr(describeError(e));
      keep();
    } finally {
      setBusy(false);
    }
  };
  return (
    <li class="flex flex-col gap-1 px-3 py-2" data-blocker={`${props.blocker.kind}:${props.blocker.name}`}>
      <div class="flex items-center gap-2">
        <span class="badge badge-ghost badge-sm flex-none">{KIND_LABEL[props.blocker.kind]}</span>
        <span class="min-w-0 flex-1 truncate text-sm">
          <Show when={href()} fallback={<span>{props.blocker.label}</span>}>
            <a class="link" href={href()} onClick={(e) => props.follow(e, href()!)}>
              {props.blocker.label}
            </a>
          </Show>
        </span>
        <Show
          when={armed()}
          fallback={
            <Button size="xs" intent="quiet" icon={Trash} onClick={arm} label={`Delete ${props.blocker.kind} ${props.blocker.label}`}>
              Delete
            </Button>
          }
        >
          <Button reads size="xs" intent="quiet" onClick={keep} disabled={busy()}>
            Keep
          </Button>
          <Show when={!warning.refused()}>
            <Button size="xs" intent="danger" loading={busy()} disabled={warning.asking()} onClick={() => void remove()} label={`Confirm delete ${props.blocker.kind} ${props.blocker.label}`}>
              Delete {props.blocker.kind}
            </Button>
          </Show>
        </Show>
      </div>
      <WarningNote text={warning.text()} asking={warning.asking()} />
      <Show when={err()}>
        <p class="text-xs text-error">{err()}</p>
      </Show>
    </li>
  );
}

// mountConfirmHost renders a bare host on document.body (no router: links
// are plain hrefs) and returns its disposer.
export function mountConfirmHost(): () => void {
  const el = document.createElement("div");
  el.dataset.confirmHost = "";
  document.body.appendChild(el);
  const dispose = render(() => <ConfirmHost />, el);
  return () => {
    dispose();
    el.remove();
  };
}

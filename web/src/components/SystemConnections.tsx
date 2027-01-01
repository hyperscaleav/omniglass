import { For, Show, createSignal, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";

import Button from "./Button";
import ConnectionIcon, { pointsSomewhere } from "./ConnectionIcon";
import LoadFailed from "./LoadFailed";
import Tooltip from "./ui/Tooltip";
import { Ban, Check, Pencil, RotateCcw, X } from "./icons";
import { can, useMe } from "../lib/auth";
import { withBase } from "../lib/base";
import { confirmAction } from "../lib/confirm";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { revalidated, useRead } from "../lib/read";
import {
  SOURCE_WORDS,
  applyConnections,
  chooseConnection,
  followStandard,
  kindLabel,
  portText,
  systemConnectionsLive,
  type SystemConnection,
} from "../lib/standard_connections";

// SystemConnections lists the connections between this system's components and
// where each comes from (#3809). A row the standard expects and nobody has made
// reads To apply; Apply makes it, or removes one the standard no longer names.
// A row of the standard can differ here: another port, or not wired here, and
// back to the standard. Nothing shows for a system with none.

type End = SystemConnection["from"];

function EndCell(p: { kind: string; end: End }): JSX.Element {
  return (
    <span>
      <Show when={p.end.component.id} fallback={<span>{entityLabel(p.end.component)}</span>}>
        <a class="link link-hover font-medium" href={withBase(`/components/${encodeURIComponent(p.end.component.name)}`)}>
          {entityLabel(p.end.component)}
        </a>
      </Show>
      <Show when={p.end.port}>
        <span class="pl-1 font-data text-xs text-muted">{portText(p.kind, p.end.port)}</span>
      </Show>
    </span>
  );
}

// What the standard names, on a row that is not as it says.
const expected = (c: SystemConnection): string =>
  [
    c.expected_kind && c.expected_kind !== c.kind ? kindLabel(c.expected_kind) : "",
    portText(c.expected_kind || c.kind, c.expected_from_port),
    c.expected_to_port ? `into ${portText(c.expected_kind || c.kind, c.expected_to_port)}` : "",
  ]
    .filter(Boolean)
    .join(" ");

export default function SystemConnections(props: { name: string; canUpdate: boolean }): JSX.Element {
  const me = useMe();
  const q = useRead(systemConnectionsLive, () => [props.name] as const);
  const rows = () => q.data ?? [];
  const waiting = () => rows().filter((r) => r.state === "to_apply");
  // Only making a connection takes command:issue; giving one up does not.
  const canApply = () =>
    props.canUpdate &&
    can(me.data, "component", "update") &&
    (waiting().every((r) => r.change === "remove") || can(me.data, "command", "issue"));
  const [err, setErr] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  // The line whose ports are open for editing.
  const [open, setOpen] = createSignal<string | null>(null);
  const canChoose = () => props.canUpdate && can(me.data, "component", "update");
  // Another port, and going back, make a connection, as Apply does.
  const canMake = () => canChoose() && can(me.data, "command", "issue");

  async function run(act: () => Promise<void>): Promise<boolean> {
    setErr(null);
    setBusy(true);
    try {
      await act();
      await revalidated();
      return true;
    } catch (e) {
      setErr(describeError(e));
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function unwire(line: string, c: SystemConnection) {
    const title = `Say the ${kindLabel(c.kind)} into ${entityLabel(c.to.component)} is not wired here?`;
    const body = c.relationship_id ? "The connection ends unless another system or a person also uses it." : "This system stops expecting it.";
    if (!(await confirmAction({ title, body, confirmLabel: "Not wired here", tone: "danger" }))) return;
    await run(() => chooseConnection(props.name, line, { not_wired: true }));
  }

  return (
    <>
      <Show when={q.error}>
        <LoadFailed what="connections" error={q.error} retrying={q.isFetching} onRetry={() => q.refetch()} />
      </Show>
      <Show when={rows().length}>
        <section class="flex flex-col gap-2" data-testid="system-connections" aria-label="Connections">
          <div class="flex items-center justify-between gap-2">
            <span class="eyebrow">Connections</span>
            <Show when={waiting().length && canApply()}>
              <Button size="xs" intent="action" loading={busy()} onClick={() => void run(() => applyConnections(props.name))}>Apply</Button>
            </Show>
          </div>
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{err()}</span></div>
          </Show>
          <ul class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
            <For each={rows()}>
              {(c) => (
                <li class="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-sm" data-source={c.source} data-state={c.state}>
                  <Tooltip as="span" class="text-muted" content={kindLabel(c.kind)}>
                    <ConnectionIcon way={c.kind} />
                    <span class="sr-only">{kindLabel(c.kind)}</span>
                  </Tooltip>
                  <span class="min-w-0 flex-1">
                    <EndCell kind={c.kind} end={c.from} />
                    <span class="px-1.5 text-faint">{pointsSomewhere(c.kind) ? "→" : "–"}</span>
                    <EndCell kind={c.kind} end={c.to} />
                    <Show when={expected(c)}>
                      <span class="block text-xs text-muted">Standard: {expected(c)}</span>
                    </Show>
                    <Show when={c.blocked_by}>
                      {(by) => (
                        <span class="block text-xs text-muted">
                          Input held by {entityLabel(by())} {portText(c.kind, c.blocked_by_port)}
                        </span>
                      )}
                    </Show>
                  </span>
                  <Show when={c.state === "to_apply"}>
                    <span class="badge badge-warning badge-soft badge-sm">{c.change === "remove" ? "To apply: remove" : "To apply"}</span>
                  </Show>
                  <Show when={c.state === "blocked"}>
                    <span class="badge badge-error badge-soft badge-sm">Blocked</span>
                  </Show>
                  <Show when={SOURCE_WORDS[c.source]}>
                    <span class="badge badge-ghost badge-sm">{SOURCE_WORDS[c.source]}</span>
                  </Show>
                  <Show when={canChoose() ? c.standard_connection_id : undefined}>
                    {(line) => {
                      const into = () => entityLabel(c.to.component);
                      return (
                        <span class="flex gap-1">
                          <Show when={c.state !== "not_wired"}>
                            <Show when={canMake()}>
                              <Button square size="xs" icon={Pencil} label={`Change ports into ${into()}`} title="Change ports" disabled={busy()} onClick={() => setOpen(line())} />
                            </Show>
                            <Button square size="xs" icon={Ban} label={`Not wired here: into ${into()}`} title="Not wired here" disabled={busy()} onClick={() => void unwire(line(), c)} />
                          </Show>
                          <Show when={c.chosen && canMake()}>
                            <Button square size="xs" icon={RotateCcw} label={`Use the standard into ${into()}`} title="Use the standard" disabled={busy()} onClick={() => void run(() => followStandard(props.name, line()))} />
                          </Show>
                        </span>
                      );
                    }}
                  </Show>
                  <Show when={canMake() && c.state !== "not_wired" && open() === c.standard_connection_id && c.standard_connection_id}>
                    {(line) => (
                      <PortsForm
                        row={c}
                        onSave={async (body) => {
                          if (await run(() => chooseConnection(props.name, line(), body))) setOpen(null);
                        }}
                        onClose={() => setOpen(null)}
                      />
                    )}
                  </Show>
                </li>
              )}
            </For>
          </ul>
        </section>
      </Show>
    </>
  );
}

// PortsForm edits the two ports of one row. Saving sends each port that was
// edited, and each one shown that is not the standard's, so what the form shows
// is what the system keeps. Closing it writes nothing.
function PortsForm(p: {
  row: SystemConnection;
  onSave: (body: { from_port?: string; to_port?: string }) => void;
  onClose: () => void;
}): JSX.Element {
  // What the form opened with: a later read does not rewrite what is typed.
  const opened = untrack(() => ({ from: p.row.from.port ?? "", to: p.row.to.port ?? "" }));
  const standard = untrack(() => ({ from: p.row.expected_from_port || opened.from, to: p.row.expected_to_port || opened.to }));
  const [from, setFrom] = createSignal(opened.from);
  const [to, setTo] = createSignal(opened.to);
  const save = () => {
    const body: { from_port?: string; to_port?: string } = {};
    const kept = (typed: string, was: string, standards: string) => typed !== was || (typed !== "" && typed !== standards);
    if (kept(from().trim(), opened.from, standard.from)) body.from_port = from().trim();
    if (kept(to().trim(), opened.to, standard.to)) body.to_port = to().trim();
    if (Object.keys(body).length) p.onSave(body);
    else p.onClose();
  };
  return (
    <div class="flex w-full items-center gap-1.5">
      <input class="input input-bordered input-sm min-w-0 flex-1 font-data" aria-label="From port" placeholder="From port" value={from()} onInput={(e) => setFrom(e.currentTarget.value)} />
      <input class="input input-bordered input-sm min-w-0 flex-1 font-data" aria-label="To port" placeholder="To port" value={to()} onInput={(e) => setTo(e.currentTarget.value)} />
      <Button square size="xs" intent="action" icon={Check} label="Save ports" title="Save" onClick={save} />
      <Button reads square size="xs" icon={X} label="Cancel port edit" title="Cancel" onClick={p.onClose} />
    </div>
  );
}

import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";

import Button from "./Button";
import ConnectionIcon, { pointsSomewhere } from "./ConnectionIcon";
import LoadFailed from "./LoadFailed";
import Tooltip from "./ui/Tooltip";
import { can, useMe } from "../lib/auth";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { revalidated, useRead } from "../lib/read";
import {
  SOURCE_WORDS,
  applyConnections,
  kindLabel,
  portText,
  systemConnectionsLive,
  type SystemConnection,
} from "../lib/standard_connections";

// SystemConnections lists the connections between this system's components and
// where each comes from (#3809). A row the standard expects and nobody has made
// reads To apply; Apply makes it, or removes one the standard no longer names. Nothing shows for a system with none.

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

  async function apply() {
    setErr(null);
    setBusy(true);
    try {
      await applyConnections(props.name);
      await revalidated();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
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
              <Button size="xs" intent="action" loading={busy()} onClick={() => void apply()}>Apply</Button>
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
                </li>
              )}
            </For>
          </ul>
        </section>
      </Show>
    </>
  );
}

import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useSearchParams } from "@solidjs/router";

import Page from "../components/Page";
import ApprovalList from "../components/ApprovalList";
import Button from "../components/Button";
import InfoTip from "../components/InfoTip";
import LocationSelect from "../components/LocationSelect";
import SegmentedControl from "../components/ui/SegmentedControl";
import { CircleCheck, RotateCcw } from "../components/icons";
import { can, useMe } from "../lib/auth";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { useRead } from "../lib/read";
import { approvalsQuery } from "../lib/approvals";
import { componentRef, componentsQuery } from "../lib/components";

// Approvals (#3761): the approvals inbox, every change that is pending an
// approver in one list (ApprovalList). Each row says what kind it is, what it is
// about (a record and its service, or a port and its switch), what it matched on, and
// what approving it links to. The filters are the address (?kind=&upstream=&location=),
// as the alarm queue's are.

const HINTS = {
  page: "Links a driver's match proposes for a service's records, and connections a switch proposes for its ports. Nothing links until someone approves it. Where a slot of the system asks for the service, the link fills it too. Approving or rejecting takes edit and command rights on both ends, or edit rights on both when one is a system. A rejected one stays gone until something else is found.",
  empty: "Links a driver's match proposes, and connections a switch proposes, are pending here until someone decides them.",
};

// The list reads again this often, as the rule lists do.
const LIST_POLL_MS = 10_000;

const KIND_OPTIONS = [
  { value: "", label: "All" },
  { value: "first_match", label: "First matches" },
  { value: "ambiguous_match", label: "Ambiguous matches" },
  { value: "link_move", label: "Link moves" },
  { value: "re_point", label: "Re-points" },
  { value: "proposed_connection", label: "Connections" },
];

export default function Approvals(): JSX.Element {
  const me = useMe();
  const may = () => can(me.data, "component", "update");
  const [params, setParams] = useSearchParams();
  const kind = () => (typeof params.kind === "string" ? params.kind : "");
  const location = () => (typeof params.location === "string" ? params.location : "");
  const upstream = () => (typeof params.upstream === "string" ? params.upstream : "");
  const items = useRead(approvalsQuery, () => may() && ([kind(), location(), upstream()] as const), { retry: false, refetchInterval: LIST_POLL_MS });
  const rows = () => items.data ?? [];
  const filtered = () => !!(kind() || location() || upstream());

  // The services and switches to filter by: those with something pending, as the lists read
  // so far named them, so picking one does not take the others away.
  const [services, setServices] = createSignal<ReadonlyMap<string, string>>(new Map());
  createEffect(rows, (list) => {
    setServices((cur) => {
      const next = new Map(cur);
      for (const a of list) if (a.upstream) next.set(a.upstream.id, entityLabel(a.upstream));
      return next.size === cur.size ? cur : next;
    });
  });

  // Each service as the address names it (componentRef), its name or its uuid. The
  // address may hold either, and selects the same service.
  const components = useRead(componentsQuery, () => services().size > 0 && ([] as const));
  const options = createMemo(() => [...services()].map(([id, label]) => ({ id, label, ref: componentRef(components.data, id) })));
  const picked = () => options().find((o) => o.id === upstream() || o.ref === upstream());

  const title = (
    <span class="flex items-center gap-2">
      Approvals
      <InfoTip text={HINTS.page} label="Approvals" />
    </span>
  );

  return (
    <Page
      title={title}
      actions={
        <Show when={may()}>
          <div class="flex flex-wrap items-center gap-2">
            <SegmentedControl
              label="Kind"
              size="sm"
              options={KIND_OPTIONS}
              value={kind()}
              onChange={(v) => setParams({ kind: v || undefined }, { replace: true })}
              data-testid="approvals-kind"
            />
            <Show when={services().size > 1 || upstream()}>
              <select
                class="select select-bordered select-sm w-56"
                aria-label="Service or switch"
                value={picked()?.ref ?? upstream()}
                onChange={(e) => setParams({ upstream: e.currentTarget.value || undefined }, { replace: true })}
              >
                <option value="">Every service and switch</option>
                <Show when={upstream() && !picked()}>
                  <option value={upstream()} selected>{upstream()}</option>
                </Show>
                <For each={options()}>{(o) => <option value={o.ref} selected={o.id === picked()?.id}>{o.label}</option>}</For>
              </select>
            </Show>
            <LocationSelect
              class="select select-bordered select-sm w-56 text-left"
              value={location()}
              rootLabel="Every location"
              addressOf={(l) => l.name}
              onChange={(v) => setParams({ location: v || undefined }, { replace: true })}
            />
          </div>
        </Show>
      }
    >
      <Show when={me.data && !may()}>
        <div role="alert" class="alert alert-warning alert-soft text-sm" data-testid="approvals-denied">
          <span>
            Your role does not include <span class="font-data">component:update</span>, so nothing here is pending for you. An administrator grants it.
          </span>
        </div>
      </Show>

      <Show when={may()}>
        <Show when={items.isPending}>
          <div class="card border border-base-300 bg-base-200 p-4" aria-busy="true" data-testid="approvals-loading">
            <For each={[0, 1, 2, 3]}>{() => <div class="skeleton mb-2 h-12 w-full" />}</For>
          </div>
        </Show>

        <Show when={items.error && !items.data}>
          <div role="alert" class="alert alert-error alert-soft flex items-center justify-between" data-testid="approvals-error">
            <span>Could not read what is pending: {describeError(items.error)}</span>
            <Button reads icon={RotateCcw} loading={items.isFetching} onClick={() => void items.refetch()}>Retry</Button>
          </div>
        </Show>

        <ApprovalList rows={rows()} />

        <Show when={items.data && rows().length === 0}>
          <section class="card border border-base-300 bg-base-200" data-testid="approvals-empty">
            <div class="card-body items-center gap-3 p-10 text-center">
              <span class="text-faint"><CircleCheck size={32} /></span>
              <div class="flex items-center gap-1.5">
                <h2 class="text-base font-semibold">{filtered() ? "Nothing pending here" : "Nothing pending for you"}</h2>
                <InfoTip text={HINTS.empty} label="Nothing pending" />
              </div>
              <Show when={filtered()}>
                <Button reads onClick={() => setParams({ kind: undefined, location: undefined, upstream: undefined }, { replace: true })}>Show everything</Button>
              </Show>
            </div>
          </section>
        </Show>
      </Show>
    </Page>
  );
}

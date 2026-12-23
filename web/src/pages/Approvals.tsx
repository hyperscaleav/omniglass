import { For, Show, createEffect, createSignal } from "solid-js";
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

// Approvals (#3761): the approvals inbox, every change that waits for an
// approver in one list (ApprovalList). Each row says what kind it is, what it is
// about (a record a service reports, and the service), why it waits, and what
// approving it links to. The filters are the address (?kind=&upstream=&location=),
// as the alarm queue's are.

const HINTS = {
  page: "Changes that wait for someone who may approve them. The driver's match only proposes, and never links: a record it finds one thing for, a record it finds several things for, a link it now says belongs elsewhere, and a record that came back under a new ID all wait here. Approving one links it; rejecting one changes nothing, and it stays gone until the match finds something else.",
  empty: "When the driver's match finds what a record is, the record waits here for someone to approve the link. So does a record with two or more things it could be, a link the match now says belongs elsewhere, and a record that came back under a new ID.",
};

const KIND_OPTIONS = [
  { value: "", label: "All" },
  { value: "first_match", label: "First matches" },
  { value: "ambiguous_match", label: "Ambiguous matches" },
  { value: "link_move", label: "Link moves" },
  { value: "re_point", label: "Re-points" },
];

export default function Approvals(): JSX.Element {
  const me = useMe();
  const may = () => can(me.data, "component", "update");
  const [params, setParams] = useSearchParams();
  const kind = () => (typeof params.kind === "string" ? params.kind : "");
  const location = () => (typeof params.location === "string" ? params.location : "");
  const upstream = () => (typeof params.upstream === "string" ? params.upstream : "");
  const items = useRead(approvalsQuery, () => may() && ([kind(), location(), upstream()] as const), { retry: false });
  const rows = () => items.data ?? [];
  const filtered = () => !!(kind() || location() || upstream());

  // The services to filter by: those with something waiting, as the lists read
  // so far named them, so picking one does not take the others away.
  const [services, setServices] = createSignal<ReadonlyMap<string, string>>(new Map());
  createEffect(rows, (list) => {
    setServices((cur) => {
      const next = new Map(cur);
      for (const a of list) if (a.upstream) next.set(a.upstream.id, entityLabel(a.upstream));
      return next.size === cur.size ? cur : next;
    });
  });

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
                aria-label="Service"
                value={upstream()}
                onChange={(e) => setParams({ upstream: e.currentTarget.value || undefined }, { replace: true })}
              >
                <option value="">Every service</option>
                <Show when={upstream() && !services().has(upstream())}>
                  <option value={upstream()}>{upstream()}</option>
                </Show>
                <For each={[...services()]}>{(s) => <option value={s[0]}>{s[1]}</option>}</For>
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
            Your role does not include <span class="font-data">component:update</span>, so nothing here waits for you. An administrator grants it.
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
            <span>Could not read what waits: {describeError(items.error)}</span>
            <Button icon={RotateCcw} loading={items.isFetching} onClick={() => void items.refetch()}>Retry</Button>
          </div>
        </Show>

        <ApprovalList rows={rows()} />

        <Show when={items.data && rows().length === 0}>
          <section class="card border border-base-300 bg-base-200" data-testid="approvals-empty">
            <div class="card-body items-center gap-3 p-10 text-center">
              <span class="text-faint"><CircleCheck size={32} /></span>
              <div class="flex items-center gap-1.5">
                <h2 class="text-base font-semibold">{filtered() ? "Nothing waits here" : "Nothing waits for you"}</h2>
                <InfoTip text={HINTS.empty} label="What waits here" />
              </div>
              <Show when={filtered()}>
                <Button onClick={() => setParams({ kind: undefined, location: undefined, upstream: undefined }, { replace: true })}>Show everything</Button>
              </Show>
            </div>
          </section>
        </Show>
      </Show>
    </Page>
  );
}

import { Show, createEffect, createMemo, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import ProposedRelationships from "./ProposedRelationships";
import RelationshipsPanel from "./RelationshipsPanel";
import ServiceApprovals from "./ServiceApprovals";
import UnmatchedRecords from "./UnmatchedRecords";
import type { RelationshipPlace } from "./RelationshipCounts";
import type { Approval } from "../lib/approvals";
import { dependenciesQuery, proposalsQuery } from "../lib/dependencies";
import { useRead } from "../lib/read";
import { subjectRelationshipsQuery } from "../lib/relationships";
import { unmatchedRecordsQuery } from "../lib/service_records";
import type { DetailHost } from "../lib/tabstate";
import type { TimeRange } from "../lib/time_range";

// RelationshipsTab is everything a component is joined to (#4036), on every
// component, in one order: the links that wait for approval, the ones discovery
// proposes, the relationships it has, and what it reports that is linked to
// nothing. Each part draws itself, and only when it has something. With nothing
// in any of them the tab says so in one line, above the button that adds the
// first relationship for someone who may.
//
// The lists are read when the tab opens, not with the page. The tab reads the
// same answers its parts do, so it asks for nothing of its own; the parts poll.

// Where each count on the Overview lands: the part, whose own list opens on the
// kind asked for.
const PART: Record<RelationshipPlace, string> = { systems: "relationships", components: "relationships", waiting: "waiting", unmatched: "unmatched" };
const PART_CLASS = "flex scroll-mt-4 flex-col gap-3 empty:hidden focus:outline-none";

export default function RelationshipsTab(props: {
  id: string;
  // Whether the caller may update this component, so may approve, match and add.
  canUpdate: boolean;
  // Whether they may decide a relationship proposed for another component.
  canDecide: boolean;
  // What waits on its records; the page reads it, for the count on the tab.
  // Undefined until it is known.
  waiting: Approval[] | undefined;
  host: DetailHost;
  range?: TimeRange;
  // The place a count opened, and that it has been shown.
  place?: RelationshipPlace;
  onPlaced?: () => void;
}): JSX.Element {
  const rels = useRead(subjectRelationshipsQuery, () => ["component", props.id] as const);
  const deps = useRead(dependenciesQuery, () => [props.id] as const);
  const proposals = useRead(proposalsQuery, () => [props.id] as const);
  const unmatched = useRead(unmatchedRecordsQuery, () => props.canUpdate && ([props.id] as const));
  const reads = () => [rels, deps, proposals, ...(props.canUpdate ? [unmatched] : [])];

  // A component that manages something may report a new thing, and one with only
  // unmatched records may get its first relationship: either keeps both polled.
  const live = createMemo(() => (rels.data?.relationships ?? []).length + (unmatched.data?.records ?? []).length > 0);
  const nothing = createMemo(
    () =>
      reads().every((r) => r.isSuccess) &&
      !live() &&
      (props.waiting ?? []).length + (deps.data?.upstreams ?? []).length + (deps.data?.dependents ?? []).length + (deps.data?.hidden ?? 0) + (proposals.data ?? []).length === 0,
  );

  // A count's place, once the lists above it are drawn, so it stays where it
  // lands. The focus goes with it: the count that was pressed is gone.
  const place = untrack(() => props.place);
  let root!: HTMLDivElement;
  createEffect(
    () => !!place && reads().every((r) => !r.isPending),
    (ready) => {
      if (!ready || !place) return;
      const t = setTimeout(() => {
        const part = root.querySelector<HTMLElement>(`[data-part="${PART[place]}"]`);
        // A part that is in sight already stays put, with the tabs above it.
        if (part && part.getBoundingClientRect().top > window.innerHeight / 2) part.scrollIntoView({ block: "start" });
        part?.focus({ preventScroll: true });
        props.onPlaced?.();
      }, 0);
      return () => clearTimeout(t);
    },
  );

  return (
    <div data-testid="relationships-tab" ref={root} class="flex min-w-0 flex-col gap-3 p-4">
      <Show when={props.canUpdate}>
        <div data-part="waiting" tabindex="-1" class={PART_CLASS}>
          <ServiceApprovals id={props.id} rows={props.waiting ?? []} />
        </div>
      </Show>
      <Show when={nothing()}><p class="text-sm text-muted">No relationships.</p></Show>
      <div class={PART_CLASS}>
        <ProposedRelationships component={props.id} canDecide={props.canDecide} />
      </div>
      {/* With no relationship yet this is only the button that adds one, which
          comes after every list. */}
      <div data-part="relationships" tabindex="-1" class={`${PART_CLASS} not-has-[section]:order-last`}>
        <RelationshipsPanel kind="component" id={props.id} canUpdate={props.canUpdate} host={props.host} range={props.range} live={live()} list={place} />
      </div>
      <div data-part="unmatched" tabindex="-1" class={PART_CLASS}>
        <UnmatchedRecords id={props.id} canUpdate={props.canUpdate} waiting={props.waiting} host={props.host} live={live()} />
      </div>
    </div>
  );
}

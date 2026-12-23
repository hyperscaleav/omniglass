import { Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";

import ApprovalList from "./ApprovalList";
import { APPROVALS_PREFIX, approvalsQuery } from "../lib/approvals";
import { LEAF_POLL_MS } from "../lib/component_leaf";
import { revalidated, useRead } from "../lib/read";
import { subjectRelationshipsQuery } from "../lib/relationships";
import { unmatchedRecordsQuery } from "../lib/service_records";

const HINT =
  "What this service's records match. Nothing links until someone approves it. A link brings the record's values in and lets commands out. A system can match once a component in it is linked.";

// ServiceApprovals is what waits for an approver on one service's records
// (#3889): the Approvals list for this service alone, first on its Overview, to
// pick and approve in one go. That is where someone sets a new platform up. It
// draws nothing while nothing waits.
//
// Only a component that reports on others has anything here: one that manages or
// schedules something, or did, or a new one whose records are all unmatched.
export default function ServiceApprovals(props: { id: string; reports: boolean; canUpdate: boolean }): JSX.Element {
  const unmatchedQ = useRead(unmatchedRecordsQuery, () => props.canUpdate && ([props.id] as const));
  const asks = createMemo(() => props.canUpdate && (props.reports || (unmatchedQ.data?.records ?? []).length > 0));
  const waitingQ = useRead(approvalsQuery, () => asks() && (["", "", props.id] as const), {
    refetchInterval: () => (asks() ? LEAF_POLL_MS : false) as number | false,
  });
  // What the page's relationship cards show changes with a decision too.
  const decided = () => revalidated([subjectRelationshipsQuery.keyFor("component", props.id), unmatchedRecordsQuery.keyFor(props.id), APPROVALS_PREFIX]);
  return (
    <Show when={props.canUpdate}>
      <ApprovalList rows={waitingQ.data ?? []} title="Waiting for approval" hint={HINT} ofOne onDecided={decided} />
    </Show>
  );
}

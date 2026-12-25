import type { JSX } from "@solidjs/web";

import ApprovalList from "./ApprovalList";
import { APPROVALS_PREFIX, type Approval } from "../lib/approvals";
import { revalidated } from "../lib/read";
import { subjectRelationshipsQuery } from "../lib/relationships";
import { unmatchedRecordsQuery } from "../lib/service_records";

const HINT =
  "What this service's records match. Nothing links until someone approves it. A link brings the record's values in and lets commands out, so approving or rejecting one takes edit and command rights on both this service and the component, or edit rights on both this service and the system. A system can match once a component in it is linked.";

// ServiceApprovals is what waits for an approver on one service's records
// (#3889): the Approvals list for this service alone, first on its
// Relationships tab (#4036), to pick and approve in one go. That is where someone
// sets a new platform up. It draws nothing while nothing waits.
export default function ServiceApprovals(props: { id: string; rows: Approval[] }): JSX.Element {
  // What the page's relationship cards show changes with a decision too.
  const decided = () => revalidated([subjectRelationshipsQuery.keyFor("component", props.id), unmatchedRecordsQuery.keyFor(props.id), APPROVALS_PREFIX]);
  return <ApprovalList rows={props.rows} title="Waiting for approval" hint={HINT} ofOne onDecided={decided} />;
}

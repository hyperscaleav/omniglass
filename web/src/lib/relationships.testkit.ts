import type { RelationshipTypeBody } from "../api/api.gen";
import { catalogOf } from "./relationships";

// The relationship type catalog as GET /relationship-types answers it, for a
// test whose subject is a page that reads it. Only what the console reads is
// filled in, and it is the shipped catalog's (internal/relationship/types.yaml).
const type = (t: Partial<RelationshipTypeBody> & Pick<RelationshipTypeBody, "name" | "upstream_verb" | "downstream_verb">): RelationshipTypeBody =>
  ({
    upstream_kinds: ["component"],
    downstream_kinds: ["component"],
    upstream_instances: [],
    upstream_instance_required: false,
    downstream_instances: [],
    extra_columns: [],
    upstream_permission: "update",
    on_delete: { upstream: "removed", downstream: "removed" },
    quorum_allowed: false,
    fills_slots: false,
    proposals: true,
    freshness: "next_poll",
    behaviors: [],
    ...t,
  }) as RelationshipTypeBody;

const explains = { name: "explains", scopes: ["instance_state"] };

export const CATALOG_LIST: RelationshipTypeBody[] = [
  type({ name: "connection", upstream_verb: "connects", downstream_verb: "connected through", upstream_instances: ["ports"], behaviors: [explains, { name: "gates" }] }),
  type({ name: "host", upstream_verb: "hosts", downstream_verb: "runs on", upstream_instances: ["card-slots"], upstream_permission: "read", behaviors: [explains] }),
  type({
    name: "management",
    upstream_verb: "manages",
    downstream_verb: "managed by",
    upstream_instances: ["records", "ports"],
    upstream_instance_required: true,
    extra_columns: ["key", "value"],
    behaviors: [{ name: "explains", scopes: ["sent_commands"] }],
  }),
  type({
    name: "observation",
    upstream_verb: "observes",
    downstream_verb: "observed by",
    downstream_kinds: ["component", "system"],
    upstream_instances: ["records", "card-slots"],
    upstream_instance_required: true,
    extra_columns: ["key", "value"],
    behaviors: [{ name: "explains", scopes: ["routed_values"] }],
  }),
  type({ name: "power", upstream_verb: "powers", downstream_verb: "powered by", upstream_instances: ["outlets", "ports", "outputs"], upstream_instance_required: true, downstream_instances: ["supplies"], behaviors: [explains] }),
  type({ name: "signal", upstream_verb: "sends signal to", downstream_verb: "gets signal from", upstream_instances: ["outputs"], downstream_instances: ["inputs"], extra_columns: ["carries"], upstream_permission: "read", behaviors: [explains] }),
];

export const CATALOG = catalogOf(CATALOG_LIST);

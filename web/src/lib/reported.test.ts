import { describe, it, expect } from "vitest";
import type { ReportedValueBody } from "../api/api.gen";
import { keyRows } from "./telemetry";
import { reportedItems } from "./reported";

const T = "2026-12-17T10:00:00Z";
const row = (over: Partial<ReportedValueBody>): ReportedValueBody =>
  ({ kind: "property", key: "peripheral-kind", owner_kind: "system", owner: "room", owner_id: "s1", ts: T, observed_at: T, value: "camera", ...over }) as ReportedValueBody;

describe("reportedItems", () => {
  it("makes rows of one key one key row, with each row folded under it", () => {
    const { items } = reportedItems([row({ instance: "a" }), row({ instance: "b" }), row({ instance: "c" })]);
    const keys = keyRows(items);
    expect(keys).toHaveLength(1);
    expect(keys[0]!.instances).toHaveLength(3);
  });

  it("keeps two endpoints of one key as two lines, each named by its endpoint", () => {
    const { items } = reportedItems([row({ key: "meeting-active", endpoint: "https" }), row({ key: "meeting-active", endpoint: "webhook" })]);
    expect(keyRows(items).map((k) => k.label)).toEqual(["meeting-active via https", "meeting-active via webhook"]);
  });

  it("says which things an item landed on, and which have ended", () => {
    const { items, owners, ended } = reportedItems([row({ owner_id: "s1" }), row({ owner_id: "s2", relationship_ended: true })]);
    expect(items.map((i) => owners.get(i.id))).toEqual(["s1", "s2"]);
    expect([...ended]).toEqual([items[1]!.id]);
  });

  it("carries observed_at as the exact observation, the field Last observed reads", () => {
    const { items } = reportedItems([row({ observed_at: "2026-12-17T10:00:07Z", ts: "2020-01-01T00:00:00Z" })]);
    expect(items[0]!.observed).toEqual({ at: "2026-12-17T10:00:07Z", exact: true });
  });
});

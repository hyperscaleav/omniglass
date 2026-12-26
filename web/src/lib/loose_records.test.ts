import { createRoot, createSignal, flush } from "solid-js";
import { describe, expect, it } from "vitest";
import { createLooseRecords, looseRecords } from "./loose_records";
import type { Approval } from "./approvals";
import type { UnmatchedRecord } from "./service_records";

const record = (value: string, key = "ucc-device-id") => ({ key, value }) as UnmatchedRecord;
const waits = (name: string, key: string | undefined = "ucc-device-id", kind = "record") => ({ id: name, subject: { kind, name, key } }) as Approval;
const names = (rs: UnmatchedRecord[] | undefined) => rs?.map((r) => r.value);

describe("looseRecords", () => {
  it("leaves out a record the reader can see waiting, by its key and its value", () => {
    const all = [record("a"), record("b"), record("a", "ucc-room-id")];
    expect(looseRecords(all, [waits("a")]).map((r) => `${r.key} ${r.value}`)).toEqual(["ucc-device-id b", "ucc-room-id a"]);
    expect(looseRecords(all, [])).toHaveLength(3);
    // Something waiting that is no record says nothing about one.
    expect(looseRecords(all, [waits("a", "ucc-device-id", "port")])).toHaveLength(3);
  });
});

describe("createLooseRecords", () => {
  it("answers nothing until both reads have, so nothing is listed and then taken away", () => {
    createRoot((dispose) => {
      const [records, setRecords] = createSignal<UnmatchedRecord[] | undefined>(undefined, { ownedWrite: true });
      const [waiting, setWaiting] = createSignal<Approval[] | undefined>(undefined, { ownedWrite: true });
      const loose = createLooseRecords(records, waiting);
      setRecords([record("a"), record("b")]);
      flush();
      expect(loose()).toBeUndefined();
      setWaiting([waits("a")]);
      flush();
      expect(names(loose())).toEqual(["b"]);
      dispose();
    });
  });

  it("keeps a record that left the waiting list out until the records are read again", () => {
    createRoot((dispose) => {
      const [records, setRecords] = createSignal<UnmatchedRecord[]>([record("a"), record("b")], { ownedWrite: true });
      const [waiting, setWaiting] = createSignal<Approval[]>([waits("a")], { ownedWrite: true });
      const loose = createLooseRecords(records, waiting);
      expect(names(loose())).toEqual(["b"]);
      setWaiting([]);
      flush();
      expect(names(loose())).toEqual(["b"]);
      // Approved: it is gone. Rejected: it is back.
      setRecords([record("a"), record("b")]);
      flush();
      expect(names(loose())).toEqual(["a", "b"]);
      dispose();
    });
  });
});

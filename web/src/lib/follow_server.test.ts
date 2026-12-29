import { describe, it, expect } from "vitest";
import { createSignal, flush } from "solid-js";
import { renderRoot } from "../testing/render";
import { followServer } from "./follow_server";

type Row = { label: string; hits: number };

function form(first: Row | undefined) {
  const [row, setRow] = createSignal<Row | undefined>(first);
  const [draft, setDraft] = createSignal<string | undefined>(first?.label);
  const loads: string[] = [];
  const { result } = renderRoot(() =>
    followServer({ row, draftOf: (r) => r.label, draft, load: (d) => { loads.push(d); setDraft(d); } }),
  );
  flush();
  const read = (r: Row | undefined) => { setRow(r); flush(); };
  const type = (v: string) => { setDraft(v); flush(); };
  return { form: result, draft, read, type, loads };
}

describe("followServer", () => {
  it("fills an untouched form from each new read, and compares a save with it", () => {
    const f = form({ label: "Old", hits: 0 });
    f.read({ label: "New", hits: 1 });
    expect(f.draft()).toBe("New");
    expect(f.form.base).toEqual({ label: "New", hits: 1 });
  });

  it("leaves a typed draft alone, and the row it compares with", () => {
    const f = form({ label: "Old", hits: 0 });
    f.type("Mine");
    f.read({ label: "Theirs", hits: 1 });
    expect(f.draft()).toBe("Mine");
    expect(f.form.base).toEqual({ label: "Old", hits: 0 });
    expect(f.loads).toEqual([]);
  });

  it("follows again once the typing is put back", () => {
    const f = form({ label: "Old", hits: 0 });
    f.type("Mine");
    f.type("Old");
    f.read({ label: "Theirs", hits: 1 });
    expect(f.draft()).toBe("Theirs");
  });

  it("loads nothing when the form's fields did not change", () => {
    const f = form({ label: "Old", hits: 0 });
    f.read({ label: "Old", hits: 9 });
    expect(f.loads).toEqual([]);
  });

  it("fills a form that opened before the row was read, and keeps it through a read that has none", () => {
    const f = form(undefined);
    f.read({ label: "First", hits: 0 });
    f.read(undefined);
    expect(f.draft()).toBe("First");
  });
});

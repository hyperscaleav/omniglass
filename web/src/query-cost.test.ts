import { describe, it, expect } from "vitest";
import { check, exemption, measured, queryFiles } from "../e2e/querycost.mjs";

const go = (patch: string, filename = "internal/storage/a.go") => ({ filename, patch });
const table = (items: number) => `| | ${items / 10} items | ${items} items |\n|---|---|---|\n`;

describe("queryFiles", () => {
  it.each([
    ["a select", "+	rows, err := tx.Query(ctx, `select id from alarm`)"],
    ["a removed join", "-		left join alarm r on r.id = a.root_alarm_id"],
    ["a where clause", "+		where a.cleared_at is null"],
    ["an update", "+	`update alarm set root_gone = true`"],
    ["a dropped limit", "-		limit 500`"],
    ["a later line of a statement", "+		and a.cleared_at is null"],
    ["a loop", "+	for _, id := range ids {"],
    ["a lock", "+		for no key update of a skip locked"],
    ["an advisory lock", "+	select pg_advisory_xact_lock($1)"],
    ["a call that runs a query", "+	if err := tx.QueryRow(ctx, oneSQL, id).Scan(&n); err != nil {"],
  ])("counts %s", (_, patch) => expect(queryFiles([go(patch)])).toEqual(["internal/storage/a.go"]));
  it.each([
    ["a context line", " 	select id from alarm"],
    ["a comment", "+	// select the alarms from the list"],
    ["plain Go", "+	update(id)\n+	return x"],
    ["a URL's query", "+	q := r.URL.Query()"],
  ])("does not count %s", (_, patch) => expect(queryFiles([go(patch)])).toEqual([]));
  it.each([
    ["a loop", "+	for _, id := range ids {"],
    ["prose that starts as SQL may", "+and the limit of the fleet"],
  ])("does not count %s outside the storage package", (_, patch) =>
    expect(queryFiles([go(patch, "internal/cli/a.go")])).toEqual([]));
  it("counts a migration, whatever is in it", () =>
    expect(queryFiles([{ filename: "db/migrations/1_a.sql", patch: "+-- x" }])).toEqual(["db/migrations/1_a.sql"]));
  it("leaves out tests, test helpers and other languages", () =>
    expect(
      queryFiles([
        go("+select a from b", "internal/storage/a_test.go"),
        go("+select a from b", "internal/storage/storagetest/h.go"),
        go("+select a from b", "docs/a.md"),
      ]),
    ).toEqual([]));
  it("counts a storage file whose patch GitHub left out", () => {
    expect(queryFiles([{ filename: "internal/storage/big.go" }])).toEqual(["internal/storage/big.go"]);
    expect(queryFiles([{ filename: "internal/cli/api_gen.go" }])).toEqual([]);
  });
});

describe("the body", () => {
  it("reads the larger size of each table", () => expect(measured(table(2000) + "\n" + table(5000))).toEqual([2000, 5000]));
  it("reads no table in a fence or a comment", () => {
    expect(measured("```\n" + table(5000) + "```")).toEqual([]);
    expect(measured("<!--\n" + table(5000) + "-->")).toEqual([]);
  });
  it("reads the reason, parentheses inside it included", () => {
    expect(exemption("query-cost: none (a boot read (one row))")).toBe("a boot read (one row)");
    expect(exemption("query-cost: none")).toBe("");
    expect(exemption("nothing")).toBeNull();
  });
});

describe("check", () => {
  const files = [go("+	select id from alarm")];
  it("passes a PR that changes no query", () => expect(check({ body: "", files: [go("+	x := 1")] }).ok).toBe(true));
  it("fails a changed query with no measurement, naming the file and both ways out", () => {
    const r = check({ body: "Closes #1", files });
    expect(r.ok).toBe(false);
    expect(r.message).toContain("internal/storage/a.go");
    expect(r.message).toContain("make query-cost");
    expect(r.message).toContain("query-cost: none (");
  });
  it("passes with a table from a large run", () => expect(check({ body: table(5000), files }).ok).toBe(true));
  it("fails a table from a small run", () => {
    const r = check({ body: table(200), files });
    expect(r.ok).toBe(false);
    expect(r.message).toContain("used 200 items");
  });
  it("passes with a reason and fails without one", () => {
    expect(check({ body: "query-cost: none (runs once at boot)", files }).ok).toBe(true);
    expect(check({ body: "query-cost: none ()", files }).ok).toBe(false);
  });
});

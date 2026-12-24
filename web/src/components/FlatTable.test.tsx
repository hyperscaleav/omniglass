import "@testing-library/jest-dom/vitest";
import { describe, expect, it } from "vitest";
import { createSignal } from "solid-js";
import { fireEvent, flush, render, screen, within } from "../testing/render";
import FlatTable from "./FlatTable";
import { NAME_MIN_W } from "./TreeList";
import { tableProblems } from "../testing/cellwords";

// FlatTable (#3093): the table FlatList draws, as a primitive another list
// (the Telemetry tab) consumes without the list shell: aligned columns,
// heading rows for a grouping, rows kept by key across a poll, and a trailing
// actions cell on every row.
type R = { id: string; v: number; head?: string };

describe("FlatTable", () => {
  const columns = [
    { key: "id", label: "Name", cell: (r: R) => <span>{r.id}</span> },
    { key: "v", label: "Value", cell: (r: R) => <span data-testid={`v-${r.id}`}>{r.v}</span>, cellClass: "font-data" },
  ];

  it("draws a row per item under the column headers, the trailing cell named by its header", () => {
    render(() => <FlatTable label="Things" columns={columns} rows={[{ id: "a", v: 1 }, { id: "b", v: 2 }]} trailing={(r) => <button type="button">Act on {r.id}</button>} trailingLabel="Actions" />);
    const table = screen.getByRole("table", { name: "Things" });
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Name", "Value", "Actions"]);
    expect(within(table).getAllByRole("row").slice(1).map((r) => r.textContent)).toEqual(["a1Act on a", "b2Act on b"]);
    expect(screen.getByTestId("v-a").parentElement).toHaveClass("font-data");
  });

  it("draws a column's own header content where it has one, reactive to what it reads (#3094)", () => {
    const [at, setAt] = createSignal<string | undefined>(undefined);
    const cols = [columns[0], { ...columns[1], label: "Trend", head: () => <span data-testid="trend-head">Trend{at() ? ` · ${at()}` : ""}</span> }];
    render(() => <FlatTable columns={cols} rows={[{ id: "a", v: 1 }]} />);
    expect(screen.getByTestId("trend-head").textContent).toBe("Trend");
    setAt("05:43:25 PM");
    flush();
    expect(screen.getByTestId("trend-head").textContent).toBe("Trend · 05:43:25 PM");
    expect(screen.getAllByRole("columnheader")[1]).toContainElement(screen.getByTestId("trend-head"));
  });

  it("gives a fixed layout's Name the floor TreeList gives it, so the card scrolls before Name is squeezed out (#3329)", () => {
    const cols = [columns[0], { ...columns[1], width: "120px" }, { key: "w", label: "W", width: "90px", cell: () => <span /> }];
    render(() => <FlatTable label="Things" fixedLayout columns={cols} rows={[{ id: "a", v: 1 }]} trailing={() => <span />} trailingLabel="Actions" />);
    expect(screen.getByRole("table", { name: "Things" }).style.minWidth).toBe(`${120 + 90 + 40 + NAME_MIN_W}px`);
  });

  it("holds the trailing cell at 40px even beside a column that takes the spare width (#3094)", () => {
    render(() => <FlatTable label="Things" columns={[{ ...columns[0], headClass: "w-full" }, columns[1]]} rows={[{ id: "a", v: 1 }]} trailing={() => <span />} trailingLabel="Actions" />);
    for (const c of [screen.getAllByRole("columnheader").at(-1)!, screen.getByTestId("row-actions")]) expect(c).toHaveClass("w-10", "min-w-10");
  });

  it("draws a heading row across every column for a group", () => {
    const rows: R[] = [{ id: "g", v: 0, head: "Ports · 2" }, { id: "a", v: 1 }];
    render(() => <FlatTable columns={columns} rows={rows} heading={(r) => (r.head ? { label: r.head, level: 1 } : undefined)} trailing={() => <span />} />);
    const head = screen.getByText("Ports · 2").closest("td")!;
    expect(head).toHaveAttribute("colspan", "3");
    expect(head.closest("tr")).toHaveAttribute("data-level", "1");
  });

  it("keeps a row's DOM across fresh objects of the same key, as a poll hands back", () => {
    const [rows, setRows] = createSignal<R[]>([{ id: "a", v: 1 }]);
    render(() => <FlatTable columns={columns} rows={rows()} rowKey={(r) => r.id} />);
    const before = screen.getByText("a").closest("tr");
    setRows([{ id: "a", v: 5 }]);
    flush();
    expect(screen.getByText("a").closest("tr")).toBe(before);
    expect(screen.getByTestId("v-a").textContent).toBe("5");
  });

  it("draws a cellAt cell once per kept row, reading the newest row through its accessor", () => {
    const [rows, setRows] = createSignal<R[]>([{ id: "a", v: 1 }]);
    let draws = 0;
    const cols = [{ key: "v", label: "Value", cellAt: (r: () => R) => { draws++; return <span data-testid="live">{r().v}</span>; } }];
    render(() => <FlatTable columns={cols} rows={rows()} rowKey={(r) => r.id} trailingAt={(r) => <button type="button">menu {r().id}</button>} />);
    const node = screen.getByTestId("live");
    setRows([{ id: "a", v: 7 }]);
    flush();
    expect(screen.getByTestId("live")).toBe(node);
    expect(node.textContent).toBe("7");
    expect(draws).toBe(1);
    expect(screen.getByRole("button", { name: "menu a" })).toBeInTheDocument();
  });

  it("sorts from a header button and says so with aria-sort", () => {
    const [sort, setSort] = createSignal<{ key: string; dir: 1 | -1 } | null>(null);
    render(() => <FlatTable columns={[{ ...columns[0], sortVal: (r: R) => r.id }]} rows={[]} sort={sort()} onSort={(k) => setSort({ key: k, dir: 1 })} />);
    const th = screen.getByRole("columnheader", { name: "Name" });
    expect(th).toHaveAttribute("aria-sort", "none");
    fireEvent.click(screen.getByRole("button", { name: "Name" }));
    expect(th).toHaveAttribute("aria-sort", "ascending");
  });

  it("shows its fallback with no rows, and no header when asked not to", () => {
    render(() => <FlatTable columns={columns} rows={[]} showHead={false} fallback={<tr><td>nothing</td></tr>} />);
    expect(screen.getByText("nothing")).toBeInTheDocument();
    expect(screen.queryByRole("columnheader")).toBeNull();
  });

  // The test build fails a cell that reads as a sentence (test-setup.ts, "Words
  // on screen"); a column of text a person wrote says so with freeText.
  it("lets a freeText column hold a sentence a person wrote", () => {
    const cols = [columns[0], { key: "m", label: "Message", freeText: true, cell: (r: R) => <span>{r.head}</span> }];
    render(() => <FlatTable label="Notes" columns={cols} rows={[{ id: "a", v: 1, head: "The projector lamp is nearly spent." }]} />);
    const cell = screen.getByText("The projector lamp is nearly spent.").closest("td")!;
    expect(cell).toHaveAttribute("data-free-text");
    expect(tableProblems(screen.getByRole("table", { name: "Notes" }))).toEqual([]);
  });
});

import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { createSignal } from "solid-js";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import FlatList from "./FlatList";
import type { BladeDef } from "../lib/blades";

// The blades config's per-row kind: a mixed-kind surface maps each row to its
// own registry blade via `rowKind`, while every single-kind page keeps passing
// only `rootKind` and behaves exactly as before. No shipped page maps rowKind
// today; this pin holds the contract for the next mixed-kind surface, and the
// fallback pin means adding one can never change a shipped page's blade routing.

type R = { id: string; kind: string };

const rows: R[] = [
  { id: "alpha", kind: "x" },
  { id: "beta", kind: "y" },
];

const registry: Record<string, BladeDef> = {
  x: { Title: (p) => <>x {p.id}</>, Body: (p) => <div>x-body {p.id}</div> },
  y: { Title: (p) => <>y {p.id}</>, Body: (p) => <div>y-body {p.id}</div> },
};

function mount(rowKind?: (r: R) => string) {
  render(() => (
    <FlatList<R>
      config={{
        entity: { name: "thing", plural: "things" },
        rows: () => rows,
        filterKeys: [{ key: "name", type: "string", hint: "substring", get: (r) => r.id, values: () => [] }],
        columns: [{ key: "id", label: "Id", cell: (r) => <span>{r.id}</span> }],
        rowId: (r) => r.id,
        blades: { registry, rootKind: "x", ...(rowKind ? { rowKind } : {}) },
      }}
    />
  ));
}

describe("FlatList blades rowKind", () => {
  it("opens each row's blade under its rowKind when the config maps one", async () => {
    mount((r) => r.kind);
    fireEvent.click(screen.getByText("beta"));
    expect(await screen.findByText("y-body beta")).toBeInTheDocument();
  });

  it("falls back to rootKind when rowKind is absent (the single-kind pages)", async () => {
    mount();
    fireEvent.click(screen.getByText("beta"));
    expect(await screen.findByText("x-body beta")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByText("y-body beta")).toBeNull());
  });
});

// The list primitive renders rows in the order it is given (#757). Catalog
// pages hand it the server's order, which is the SQL label rule, so a new list
// picks that order up by default; sorting is the operator's, by a column header.
describe("FlatList row order", () => {
  it("renders rows as received until the operator sorts a column", () => {
    const sent = [{ id: "zulu" }, { id: "alpha" }, { id: "mike" }];
    render(() => (
      <FlatList<{ id: string }>
        config={{
          entity: { name: "thing", plural: "things" },
          rows: () => sent,
          filterKeys: [{ key: "name", type: "string", hint: "substring", get: (r) => r.id, values: () => [] }],
          columns: [{ key: "id", label: "Id", sortVal: (r) => r.id, cell: (r) => <span>{r.id}</span> }],
          rowId: (r) => r.id,
        }}
      />
    ));
    const cells = screen.getAllByRole("row").slice(1).map((tr) => tr.textContent);
    expect(cells).toEqual(["zulu", "alpha", "mike"]);
  });
});

// A list that opts in with loadingRows holds its table space while the first read
// is in flight (skeleton rows of the typical page), so the loaded rows land in
// location instead of pushing the content below them down (the probe's layout-shift
// budget, #1461). Without the opt-in the "Loading…" line is unchanged.
describe("FlatList loading placeholder", () => {
  const cfg = (loading: boolean, loadingRows?: number) => ({
    entity: { name: "thing", plural: "things" },
    rows: () => [] as R[],
    loading: () => loading,
    filterKeys: [{ key: "name", type: "string" as const, hint: "substring", get: (r: R) => r.id, values: () => [] }],
    columns: [{ key: "id", label: "Id", cell: (r: R) => <span>{r.id}</span> }],
    loadingRows,
  });

  it("renders loadingRows skeleton rows while loading, keeping the header", () => {
    render(() => <FlatList<R> config={cfg(true, 6)} />);
    expect(screen.getAllByTestId("list-loading-row")).toHaveLength(6);
    expect(screen.getByText("Id")).toBeInTheDocument();
    expect(screen.queryByText("Loading…")).toBeNull();
  });

  it("keeps the text line when loadingRows is not set", () => {
    render(() => <FlatList<R> config={cfg(true)} />);
    expect(screen.queryAllByTestId("list-loading-row")).toHaveLength(0);
    expect(screen.getByText("Loading…")).toBeInTheDocument();
  });

  it("drops the skeleton once loading ends", () => {
    render(() => <FlatList<R> config={cfg(false, 6)} />);
    expect(screen.queryAllByTestId("list-loading-row")).toHaveLength(0);
  });
});

// Sorting and opening a row are keyboard operable (#1932): the header label is a
// button, the th reports aria-sort, and an openable row has a named open control.
describe("FlatList keyboard operation", () => {
  const sent = [{ id: "zulu" }, { id: "alpha" }];
  const mountList = () =>
    render(() => (
      <FlatList<{ id: string }>
        config={{
          entity: { name: "thing", plural: "things" },
          rows: () => sent,
          filterKeys: [{ key: "name", type: "string", hint: "substring", get: (r) => r.id, values: () => [] }],
          columns: [{ key: "id", label: "Id", sortVal: (r) => r.id, cell: (r) => <span>{r.id}</span> }],
          rowId: (r) => r.id,
          rowLabel: (r) => r.id,
          detail: (r) => ({ title: r.id, body: <div>detail-{r.id}</div> }),
        }}
      />
    ));

  it("sorts from the header button and reports aria-sort", () => {
    mountList();
    const th = screen.getByRole("columnheader", { name: "Id" });
    expect(th).toHaveAttribute("aria-sort", "none");
    fireEvent.click(screen.getByRole("button", { name: "Id" }));
    expect(th).toHaveAttribute("aria-sort", "ascending");
    expect(screen.getAllByRole("row").slice(1).map((tr) => tr.textContent)).toEqual(["alpha", "zulu"]);
    fireEvent.click(screen.getByRole("button", { name: "Id" }));
    expect(th).toHaveAttribute("aria-sort", "descending");
  });

  it("names each open button by its row address when no rowLabel is set", () => {
    render(() => (
      <FlatList<{ id: string }>
        config={{
          entity: { name: "thing", plural: "things" },
          rows: () => sent,
          filterKeys: [{ key: "name", type: "string", hint: "substring", get: (r) => r.id, values: () => [] }],
          columns: [{ key: "id", label: "Id", cell: (r) => <span>{r.id}</span> }],
          rowId: (r) => r.id,
          detail: (r) => ({ title: r.id, body: <div>detail-{r.id}</div> }),
        }}
      />
    ));
    expect(screen.getByRole("button", { name: "Open thing alpha" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Open thing zulu" })).toBeInTheDocument();
  });

  it("opens a row from a named button", async () => {
    mountList();
    fireEvent.click(screen.getByRole("button", { name: "Open alpha" }));
    expect(await screen.findByText("detail-alpha")).toBeInTheDocument();
  });
});

// #2431 item 6: an empty list shows its empty state alone, no column header row
// above it; a filter that matches nothing keeps the head.
describe("FlatList empty state", () => {
  const cfg = (data: R[]) => ({
    entity: { name: "thing", plural: "things" },
    rows: () => data,
    empty: "No things yet.",
    filterKeys: [{ key: "name", type: "string" as const, hint: "substring" as const, get: (r: R) => r.id, values: () => [] }],
    columns: [{ key: "id", label: "Id", cell: (r: R) => <span>{r.id}</span> }],
  });

  it("renders no column header row when there are no rows", () => {
    render(() => <FlatList<R> config={cfg([])} />);
    expect(screen.getByText("No things yet.")).toBeInTheDocument();
    expect(screen.queryByRole("columnheader")).toBeNull();
  });

  it("keeps the column headers when rows exist", () => {
    render(() => <FlatList<R> config={cfg(rows)} />);
    expect(screen.getByRole("columnheader", { name: "Id" })).toBeInTheDocument();
  });
});

// The create button follows the caller's permission (#3465). A page builds its
// config from `me`, so `create` can change after the page is open (the session
// refetches and the caller gained or lost the permission). The primitive reads
// `create` live; a one-time read left the button stuck at its first state.
describe("FlatList create follows permission changes", () => {
  it("shows the create button when the permission arrives after mount, and hides it when it goes", async () => {
    const [allowed, setAllowed] = createSignal(false);
    render(() => (
      <FlatList<R>
        config={{
          entity: { name: "thing", plural: "things" },
          rows: () => rows,
          filterKeys: [{ key: "name", type: "string", hint: "substring", get: (r) => r.id, values: () => [] }],
          columns: [{ key: "id", label: "Id", cell: (r) => <span>{r.id}</span> }],
          rowId: (r) => r.id,
          create: allowed()
            ? { label: "New thing", can: () => allowed(), body: () => <div>form</div> }
            : undefined,
        }}
      />
    ));
    expect(screen.queryByText("New thing")).toBeNull();
    setAllowed(true);
    expect(await screen.findByText("New thing")).toBeInTheDocument();
    setAllowed(false);
    await waitFor(() => expect(screen.queryByText("New thing")).toBeNull());
  });
});

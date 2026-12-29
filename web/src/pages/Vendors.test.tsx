import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import Vendors from "./Vendors";
import { type Vendor } from "../lib/vendors";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import { saveWait } from "../lib/leave_guard";
import { clearToasts, toasts } from "../lib/toast";

// Vendors is the manufacturer catalog on the flat FlatList surface (the
// vendor picker on the component_model form). An official row is
// read-only, same invariant as the Types catalog's official rows: no edit
// pencil, no Delete. The fake server answers its reads.
const seed: Vendor[] = [
  { id: uuidFor("ven-crestron"), name: "crestron", label: "Crestron", kind: "manufacturer", namespace: "builtin", official: true, icon: "crestron-logo" },
  { id: uuidFor("ven-acme-av"), name: "acme-av", label: "Acme AV", kind: "integrator", namespace: "local", official: false, website: "https://acme.example" },
  { id: uuidFor("ven-evil-corp"), name: "evil-corp", label: "Evil Corp", kind: "manufacturer", namespace: "local", official: false, website: "javascript:alert(document.cookie)" },
];

const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

const asides = () => document.querySelectorAll("aside[data-blade]");

// over adds or replaces routes; vendors is the list the page reads.
async function mount(me: Me = admin, over: Table = {}, vendors: Vendor[] = seed) {
  const server = serve({
    "/auth/me": me,
    "/vendors": { vendors },
    "/products": { products: [] },
    ...over,
  });
  const view = render(() => <SignedIn><Vendors /></SignedIn>);
  await server.settle();
  return Object.assign(view, { server });
}

describe("Vendors page", () => {
  // The catalog list puts an UNLABELLED row at the END, not the beginning
  // (#613). The console re-sorts what the gateway already ordered, so fixing
  // `order by nullif(label, '') nulls last, name` in SQL fixed nothing an
  // operator could see: a plain `a.label.localeCompare(b.label)` is negative for
  // an empty label, so the unlabelled row was the first thing on the page. Found
  // on the live console with the server ordering already correct.
  it("sorts an unlabelled vendor last, not first", async () => {
    const { container } = await mount(admin, {}, [
      ...seed,
      { id: uuidFor("ven-unlabelled"), name: "aaa-unlabelled", label: "", kind: "manufacturer", official: false },
    ] as Vendor[]);
    await screen.findByText("Crestron");
    // The identity cell renders the label on the primary line and the name
    // below it, except on a row with no label, where the name IS the primary
    // line. Reading the rendered rows in order is what the operator sees.
    const rows = [...container.querySelectorAll("tbody tr")].map((r) => r.textContent ?? "");
    expect(rows.length).toBe(4);
    const unlabelled = rows.findIndex((t) => t.includes("aaa-unlabelled"));
    expect(unlabelled).toBe(rows.length - 1);
  });

  it("lists a seeded vendor, an official row shows the read-only note, and create opens for an admin", async () => {
    await mount();
    expect(await screen.findByText("Crestron")).toBeInTheDocument();

    // official row: one read-only note, no dead pair
    fireEvent.click(screen.getByText("Crestron"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect((await within(blade).findByTestId("footer-note")).textContent).toBe("Official, read-only");
    expect(within(blade).queryByLabelText("Edit")).toBeNull();
    expect(within(blade).queryByText("Delete")).toBeNull();

    // create is available to an admin. Anchored, because the Name field's hint
    // mentions the label it derives from.
    fireEvent.click(screen.getByRole("button", { name: /new vendor/i }));
    expect(screen.getByLabelText(/^Name/)).toBeInTheDocument();
  });

  it("a custom (non-official) row carries edit and delete", async () => {
    await mount();
    fireEvent.click(screen.getByText("Acme AV"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect(await within(blade).findByLabelText("Edit")).toBeInTheDocument();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(within(blade).getByRole("button", { name: /delete/i })).toBeInTheDocument();
  });

  it("hides New vendor for a caller without vendor:create", async () => {
    await mount(viewer);
    expect(screen.queryByText(/New vendor/i)).toBeNull();
  });

  it("renders a normal https website as a live link", async () => {
    await mount();
    fireEvent.click(screen.getByText("Acme AV"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    const link = await within(blade).findByText("https://acme.example");
    expect(link.tagName).toBe("A");
    expect(link).toHaveAttribute("href", "https://acme.example/");
  });

  it("does not render a javascript: website as a live link (stored XSS guard)", async () => {
    await mount();
    fireEvent.click(screen.getByText("Evil Corp"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    const value = await within(blade).findByText("javascript:alert(document.cookie)");
    expect(value.tagName).not.toBe("A");
    expect(blade.querySelector('a[href^="javascript:"]')).not.toBeInTheDocument();
  });

  // #579: the heading is what tells an operator which row they are looking at, so
  // it has to follow a rename. It read its accessor ONCE in the component body,
  // outside any tracking scope, and a Solid component body runs once: the refetch
  // after Save updated the row, the list, and the body, and never the heading.
  // Driving the whole save is the point. A test that only re-rendered the title
  // would have passed against the broken code.
  it("updates the blade heading when the label is saved, without reopening", async () => {
    const renamed = seed.map((v) => (v.name === "acme-av" ? { ...v, label: "Acme Audio Visual" } : v));
    let saved = false;
    await mount(admin, {
      "/vendors": () => ({ vendors: saved ? renamed : seed }),
      "PATCH /vendors/{namespace}/{name}": () => {
        saved = true;
        return renamed[1];
      },
    });
    fireEvent.click(screen.getByText("Acme AV"));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    // The heading starts on the row the operator clicked.
    const heading = blade.querySelector("header .truncate") as HTMLElement;
    await waitFor(() => expect(heading.textContent).toBe("Acme AV"));

    fireEvent.click(within(blade).getByText("Edit"));
    const input = await within(blade).findByDisplayValue("Acme AV");
    fireEvent.input(input, { target: { value: "Acme Audio Visual" } });
    fireEvent.click(within(blade).getByText("Save"));

    await waitFor(() => expect(heading.textContent).toBe("Acme Audio Visual"));
  });
});

// The catalog addresses rows by the name (ADR-0062): the first column
// shows it, and the substring filter matches it. With uuid-shaped fixture ids
// these fail when the page feeds the uuid anywhere an operator reads or types.
describe("Vendors addressing honesty (#469)", () => {
  it("shows the handle in the Name column and finds the row by it in the filter", async () => {
    await mount();
    expect(await screen.findByText("Acme AV")).toBeInTheDocument();
    const row = screen.getByText("Acme AV").closest("tr")!;
    expect(within(row).getByText("acme-av")).toBeInTheDocument();
    const input = screen.getByRole("combobox") as HTMLInputElement;
    fireEvent.input(input, { target: { value: "acme-av" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(screen.getByText("Acme AV")).toBeInTheDocument();
    expect(screen.queryByText("Crestron")).toBeNull();
  });
});

// Both identities live in one column (components/IdentityCell), so the catalog
// reads the way every other list does instead of spending a second column on the
// half of the identity that is only sometimes different.
describe("Vendors identity column", () => {
  it("carries both identities under one Name header, and no retired second column", async () => {
    await mount();
    expect(await screen.findByText("Acme AV")).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: /^Name$/ })).toBeInTheDocument();
    expect(screen.queryByRole("columnheader", { name: /label/i })).toBeNull();
    const row = screen.getByText("Acme AV").closest("tr")!;
    expect(within(row).getByText("acme-av")).toBeInTheDocument();
  });
});

// The create form's two identity fields are coupled by lib/entities: the label
// leads, the handle follows it, and a hand-edited handle is the operator's from
// then on. Vendors used to make the operator type the kebab first, unaided.
describe("Vendors create form identity", () => {
  // #4185: with no answer, the form says so and that the save may have landed.
  it("says a create with no answer may have been saved, and a refusal in the server's words", async () => {
    const { server } = await mount(admin, { "POST /vendors": () => Promise.reject(new TypeError("Failed to fetch")) });
    fireEvent.click(screen.getByRole("button", { name: /new vendor/i }));
    fireEvent.input(screen.getByLabelText(/^Label/), { target: { value: "Offline" } });
    fireEvent.click(screen.getByRole("button", { name: /^create/i }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The server could not be reached. This may or may not have been saved. Check before you try again.",
    );
    server.set("POST /vendors", () => reply({ title: "Conflict", status: 409, detail: "vendor name already exists" }, 409));
    fireEvent.click(screen.getByRole("button", { name: /^create/i }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("vendor name already exists"));
  });

  it("derives the handle from the label until the operator edits the handle", async () => {
    await mount();
    fireEvent.click(screen.getByRole("button", { name: /new vendor/i }));
    const display = screen.getByLabelText(/^Label/) as HTMLInputElement;
    const handle = screen.getByLabelText(/^Name/) as HTMLInputElement;

    fireEvent.input(display, { target: { value: "Acme AV" } });
    expect(handle.value).toBe("acme-av");
    expect(screen.getByText(/Derived from the label/)).toBeInTheDocument();

    fireEvent.input(handle, { target: { value: "acme" } });
    fireEvent.input(display, { target: { value: "Acme AV Holdings" } });
    expect(handle.value).toBe("acme");
    // And the field says so, so the operator is not left guessing whether it
    // still follows.
    expect(screen.queryByText(/Derived from the label/)).toBeNull();
  });
});

// A create closed while unanswered opens nothing when it lands (#4180).
describe("a New vendor closed before its answer", () => {
  it("opens no drawer on top of the person, and says it saved", async () => {
    saveWait.ms = 40;
    try {
      let answer!: (r: Response) => void;
      const wait = new Promise<Response>((r) => (answer = r));
      const { server } = await mount(admin, { "POST /vendors": () => wait });
      fireEvent.click(await screen.findByRole("button", { name: "New vendor" }));
      const form = await screen.findByRole("dialog", { name: "New vendor" });
      fireEvent.input(within(form).getByPlaceholderText("Boreal"), { target: { value: "Boreal" } });
      fireEvent.click(within(form).getByRole("button", { name: "Create vendor" }));
      await screen.findByText(/Still saving/);
      fireEvent.click(within(form).getByRole("button", { name: "Close" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      answer(reply({ id: uuidFor("ven-boreal"), name: "boreal", label: "Boreal", kind: "manufacturer", official: false }, 201));
      await waitFor(() => expect(toasts().map((t) => t.title)).toContain("Your save went through."));
      await server.settle();
      expect(screen.queryByRole("dialog")).toBeNull();
      expect(window.location.search).toBe("");
    } finally {
      saveWait.ms = 10_000;
      clearToasts();
    }
  });
});

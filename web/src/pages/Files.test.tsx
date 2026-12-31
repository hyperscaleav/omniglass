import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach } from "vitest";
import { render, screen, cleanup, fireEvent, waitFor } from "../testing/render";
import Files from "./Files";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pageHeader } from "../lib/handover";
import { serve } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";

// The clock stands still (#3499), so every age below is exact.
freezeClock();

afterEach(cleanup);

const me: Me = { user: { id: "u", kind: "person" }, person: { username: "root" }, permissions: [">"], grants: [] };
const file = { id: uuidFor("f1"), name: "firmware.bin", content_type: "application/octet-stream", size: 2048, sensitive: false, created_at: ago(3600_000) };

async function mount(who: Me = me) {
  const server = serve({ "/auth/me": who, "/files": { files: [file] } });
  const r = render(() => (
    <Files />
  ));
  await server.settle();
  return Object.assign(r, { server });
}

// The Files list wears the Page header, one date format, and the open chevron
// every other list's rows carry (#2447).
describe("Files list chrome (#2447)", () => {
  it("wears the Page header and the lower-case filter placeholder", async () => {
    await mount();
    expect(pageHeader()?.title).toBe("Files");
    expect(screen.getByPlaceholderText(/^filter by name/)).toBeInTheDocument();
  });

  it("shows the added time as relative with the absolute on hover, not a raw date", async () => {
    await mount();
    expect(screen.getByText("1h ago")).toBeInTheDocument();
  });

  it("gives each row the open chevron", async () => {
    await mount();
    expect(screen.getAllByTestId("row-chevron")).toHaveLength(1);
  });
});

// An upload the server would refuse is named on its field, in plain words, and
// nothing is sent (#3903).
describe("New file refuses a bad upload in plain words (#3903)", () => {
  async function openCreate() {
    const view = await mount();
    fireEvent.click(screen.getByRole("button", { name: /new file/i }));
    await view.server.settle();
    return view;
  }
  const picker = () => screen.getByLabelText("File") as HTMLInputElement;

  it("marks an empty file as soon as it is picked and posts nothing", async () => {
    const { server } = await openCreate();
    fireEvent.change(picker(), { target: { files: [new File([], "empty.txt")] } });
    expect(await screen.findByText("That file is empty. Choose a file that has something in it.")).toBeInTheDocument();
    expect(picker()).toHaveAttribute("aria-invalid", "true");
    fireEvent.click(screen.getByRole("button", { name: /upload file/i }));
    await server.settle();
    expect(server.callsTo("POST", "/files")).toHaveLength(0);
  });

  it("marks a name with a slash and posts nothing", async () => {
    const { server } = await openCreate();
    fireEvent.change(picker(), { target: { files: [new File(["x"], "a.txt")] } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "a/b.txt" } });
    await waitFor(() => expect(screen.getByRole("button", { name: /upload file/i })).not.toBeDisabled());
    fireEvent.click(screen.getByRole("button", { name: /upload file/i }));
    await server.settle();
    expect(screen.getByLabelText("Name")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByText(/without \/ or \\/, { selector: "p" })).toBeInTheDocument();
    expect(server.callsTo("POST", "/files")).toHaveLength(0);
  });
});

// The Name follows the picked file, so a wrong first pick does not leave its
// name on the right one (#3904).
describe("New file name", () => {
  async function openCreate() {
    await mount();
    fireEvent.click(screen.getByRole("button", { name: /new file/i }));
    const input = document.querySelector<HTMLInputElement>('input[type="file"]')!;
    const name = screen.getByPlaceholderText("firmware-2.1.bin") as HTMLInputElement;
    const pick = (...files: string[]) => {
      Object.defineProperty(input, "files", { configurable: true, value: files.map((f) => new File(["x"], f)) });
      fireEvent.change(input);
    };
    return { name, pick };
  }

  it("follows a second pick", async () => {
    const { name, pick } = await openCreate();
    pick("a2-empty.txt");
    expect(name.value).toBe("a2-empty.txt");
    pick("a2-notes.txt");
    expect(name.value).toBe("a2-notes.txt");
  });

  it("keeps a name the person typed", async () => {
    const { name, pick } = await openCreate();
    fireEvent.input(name, { target: { value: "release notes" } });
    pick("a2-notes.txt");
    expect(name.value).toBe("release notes");
  });

  it("follows the pick again once the typed name is cleared", async () => {
    const { name, pick } = await openCreate();
    fireEvent.input(name, { target: { value: "release notes" } });
    fireEvent.input(name, { target: { value: "" } });
    pick("a2-empty.txt");
    pick("a2-notes.txt");
    expect(name.value).toBe("a2-notes.txt");
  });

  it("drops the filled name when the pick is cancelled", async () => {
    const { name, pick } = await openCreate();
    pick("a2-empty.txt");
    pick();
    expect(name.value).toBe("");
  });
});

// The server takes a sensitive file only from a grant over everything, so the
// switch is offered on fleet_permissions alone (#4527).
describe("New file offers Sensitive (#4527)", () => {
  async function form(who: Me) {
    const { server } = await mount(who);
    fireEvent.click(screen.getByRole("button", { name: /new file/i }));
    await server.settle();
  }

  it("shows it to an admin of the whole platform", async () => {
    await form({ ...me, fleet_permissions: [">"] });
    expect(screen.getByRole("checkbox", { name: /^Sensitive/ })).toBeInTheDocument();
  });

  it("hides it from an admin of one location", async () => {
    await form({ ...me, permissions: ["file:>"], fleet_permissions: ["*:read"] });
    expect(screen.getByLabelText("Name")).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: /^Sensitive/ })).not.toBeInTheDocument();
  });
});

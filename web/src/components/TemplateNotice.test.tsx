import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "@solidjs/testing-library";
import { Router, Route, useLocation } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import TemplateNotice from "./TemplateNotice";
import { TEMPLATES_KEY } from "../lib/templates";

// The notice a created row's page shows after a create from a template (#1329):
// named by ?from=, in plain words, and dismissed by dropping the param.

let search = "";
function Host() {
  const loc = useLocation();
  return (
    <>
      <TemplateNotice />
      <span data-testid="search">{(search = loc.search)}</span>
    </>
  );
}

function mount(path: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...TEMPLATES_KEY], [{ kind: "system_template", name: "staffed-room-system", label: "Meeting Room 55" }]);
  window.history.pushState({}, "", path);
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="/systems/:id" component={Host} />
      </Router>
    </QueryClientProvider>
  ));
}

describe("TemplateNotice", () => {
  it("names the template in plain words and does not lecture", () => {
    mount("/systems/abc?from=staffed-room-system&tab=overview");
    const n = screen.getByTestId("template-notice");
    expect(n).toHaveTextContent("Started from template Meeting Room 55.");
    expect(n).not.toHaveTextContent("yours now");
    expect(n).not.toHaveTextContent("nothing points back");
    expect(n).not.toHaveTextContent("attach");
  });

  it("says one component needs attaching", () => {
    mount("/systems/abc?from=staffed-room-system&unattached=1");
    expect(screen.getByTestId("template-notice")).toHaveTextContent("1 component needs attaching.");
  });

  it("names an unknown template by its name", () => {
    mount("/systems/abc?from=gone-template");
    expect(screen.getByTestId("template-notice")).toHaveTextContent("gone-template");
  });

  // The page's time range (#2304) spells an absolute range ?from=&to= in
  // RFC 3339: that is a window, not a template, and says nothing here.
  it("says nothing for an absolute time range's ?from=", () => {
    mount("/systems/abc?from=2026-11-01T08:00:00.000Z&to=2026-11-01T09:00:00.000Z");
    expect(screen.queryByTestId("template-notice")).toBeNull();
  });

  it("renders nothing without ?from=", () => {
    mount("/systems/abc");
    expect(screen.queryByTestId("template-notice")).toBeNull();
  });

  it("says which standards the start created and what is still to attach", () => {
    mount("/systems/abc?from=staffed-room-system&created_standards=meeting-room,mr55&unattached=3");
    const n = screen.getByTestId("template-notice");
    expect(n).toHaveTextContent("3 components need attaching.");
    expect(n).toHaveTextContent("Also created the standards meeting-room, mr55.");
    expect(n).not.toHaveTextContent("yours now");
    expect(n).not.toHaveTextContent("to build to");
  });

  it("dismisses by dropping the param, keeping the rest of the address", async () => {
    mount("/systems/abc?from=staffed-room-system&tab=overview");
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    await waitFor(() => expect(screen.queryByTestId("template-notice")).toBeNull());
    expect(search).toBe("?tab=overview");
  });
});

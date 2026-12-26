import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "../testing/render";
import { tipOf } from "../test-tip";
import LocationPath from "./LocationPath";

afterEach(cleanup);

const steps = [{ label: "Headquarters" }, { label: "Tower" }, { id: "f1", label: "Floor 1" }, { label: "Hall" }];

// The one drawing of where a thing is (#4029), on every page that says it.
describe("the path of locations", () => {
  it("names every location in order, a link only on the ones the reader may open", () => {
    render(() => <LocationPath steps={steps} data-testid="p" />);
    expect(screen.getByTestId("p").textContent).toBe("Headquarters / Tower / Floor 1 / Hall");
    const links = screen.getAllByRole("link");
    expect(links.map((a) => [a.textContent, a.getAttribute("href")])).toEqual([["Floor 1", "/locations/f1"]]);
  });

  it("on one line keeps the last name whole and cuts the ones above it, with the full path in its tip", async () => {
    render(() => <LocationPath steps={steps} oneLine data-testid="p" />);
    const line = screen.getByTestId("p");
    expect(line.textContent).toBe("Headquarters / Tower / Floor 1 / Hall");
    const last = line.querySelector("[data-last]")!;
    expect(last.textContent).toBe("Hall");
    expect(last.className).toContain("flex-none");
    // The slash belongs to the last name, so it is never what gets cut.
    expect(last.previousElementSibling!.textContent).toBe(" / ");
    expect(last.previousElementSibling!.className).toContain("flex-none");
    expect(line.firstElementChild!.className).toContain("truncate");
    expect(await tipOf(line)).toBe("Headquarters / Tower / Floor 1 / Hall");
  });

  it("a click on a link does not also open the row it stands on", () => {
    const row = vi.fn();
    render(() => <div onClick={row}><LocationPath steps={steps} oneLine /></div>);
    const link = screen.getByRole("link", { name: "Floor 1" });
    link.addEventListener("click", (e) => e.preventDefault());
    fireEvent.click(link);
    expect(row).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText("Hall"));
    expect(row).toHaveBeenCalledTimes(1);
  });

  it("is nothing for no location", () => {
    const { container } = render(() => <LocationPath steps={[]} />);
    expect(container.textContent).toBe("");
  });
});

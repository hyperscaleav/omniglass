import { Show, Suspense } from "solid-js";
import { Dynamic } from "solid-js/web";
import { useQuery } from "@tanstack/solid-query";
import { useNavigate } from "@solidjs/router";
import Page from "../components/Page";
import { fleetView, FLEET_VIEW_KEY } from "../lib/fleet";
import { listLocations, LOCATIONS_KEY } from "../lib/locations";
import { listOutposts, OUTPOSTS_KEY } from "../lib/outposts";
import { can, canFleet, useMe } from "../lib/auth";
import { HEALTH_HUE, healthOf } from "../lib/health";
import { ATTENTION_CHIP, attentionCount, attentionPhrase, fleetAttentionRows } from "../lib/attention";
import { notUpCount, platformView, PLATFORM_VIEW_KEY, retryPlatformView } from "../lib/platformhealth";

// Home is the situation room. Every tile is a real, scoped read: locations,
// systems and open alarms (the fleet view), collectors (the outposts list) and
// the platform's own health. A tile that cannot say what it counts reads why
// (loading, an error, a missing permission), never a placeholder.
export default function Home() {
  const navigate = useNavigate();
  const me = useMe();
  const locs = useQuery(() => ({ queryKey: LOCATIONS_KEY, queryFn: listLocations }));
  const fleet = useQuery(() => ({ queryKey: FLEET_VIEW_KEY, queryFn: fleetView }));
  // The outposts list is fleet-wide: the server lists it only to an outpost read
  // that reaches the whole fleet (#3449), so a read held at some locations
  // neither asks for it nor shows the tile.
  const readsOutposts = () => canFleet(me.data, "outpost", "read");
  const readsPlatform = () => can(me.data, "platform", "read");
  // The Outposts tile counts the outposts list, which the outpost read opens.
  const outposts = useQuery(() => ({ queryKey: OUTPOSTS_KEY, queryFn: listOutposts, enabled: readsOutposts() }));
  // The Platform tile (#1644): the platform system's health and how many
  // outposts are not up, the door to Platform health. Shown only where the page
  // itself opens, a platform read. A platform read held for only some locations is
  // refused by the view, and the tile says so rather than reading forever.
  const platform = useQuery(() => ({ queryKey: PLATFORM_VIEW_KEY, queryFn: platformView, retry: retryPlatformView, enabled: readsPlatform() }));
  const platformHealth = () => healthOf(platform.data?.system?.health);
  const platformUnit = () => {
    const v = platform.data;
    if (!v) {
      if (!platform.error) return "reading the platform";
      return (platform.error as { status?: number }).status === 403 ? "needs a fleet-wide platform read" : "could not read the platform";
    }
    const down = notUpCount(v);
    return `${down} ${down === 1 ? "outpost" : "outposts"} not up`;
  };
  // The same count Explore's chip makes, over the same fleet view.
  const attention = () => (fleet.data ? attentionCount(fleetAttentionRows(fleet.data)) : undefined);
  const who = () => me.data?.person?.username ?? me.data?.machine?.name ?? "operator";

  return (
    <Page title={`Welcome, ${who()}`}>
      <div class="grid grid-cols-[repeat(auto-fit,minmax(190px,1fr))] gap-4">
        <Suspense fallback={<Stat label="Locations" value="…" unit="in scope" />}>
          <Stat label="Locations" value={String(locs.data?.length ?? 0)} unit="in your scope" tone="text-primary" onClick={() => navigate("/locations")} />
        </Suspense>
        <Suspense fallback={<Stat label="Open alarms" testid="home-open-alarms" value="…" unit="reading alarms" />}>
          <Stat
            label="Open alarms"
            testid="home-open-alarms"
            {...countOf(fleet.isError, fleet.data?.open_alarms, "open now in your scope", "needs a component read")}
            onClick={() => navigate("/alarms")}
          />
        </Suspense>
        <Show when={!fleet.isPending} fallback={<Stat label="Need attention" testid="home-attention" value="…" unit="reading the fleet" />}>
          <Stat
            label="Need attention"
            testid="home-attention"
            {...(fleet.isError || !attention()
              ? countOf(fleet.isError, undefined, "")
              : { value: String(attention()!.total), unit: attentionPhrase(attention()!), tone: attention()!.total > 0 ? "text-warning" : "text-primary" })}
            onClick={() => navigate(`/explore?chips=${encodeURIComponent(JSON.stringify([ATTENTION_CHIP]))}`)}
          />
        </Show>
        <Suspense fallback={<Stat label="Systems" testid="home-systems" value="…" unit="in scope" />}>
          <Stat
            label="Systems"
            testid="home-systems"
            {...countOf(fleet.isError, fleet.data && (fleet.data.systems ?? []).length, "in your scope")}
            onClick={() => navigate("/systems")}
          />
        </Suspense>
        <Show when={readsOutposts()}>
          <Suspense fallback={<Stat label="Outposts" testid="home-outposts" value="…" unit="enrolled" />}>
            <Stat
              label="Outposts"
              testid="home-outposts"
              {...countOf(outposts.isError, outposts.data && outposts.data.length, "in your scope")}
              onClick={() => navigate("/outposts")}
            />
          </Suspense>
        </Show>
        <Show when={readsPlatform()}>
          <Stat
            label="Platform"
            testid="home-platform"
            value={platformHealth() ?? "-"}
            unit={platformUnit()}
            tone={platformHealth() ? HEALTH_HUE[platformHealth()!] : undefined}
            onClick={() => navigate("/platform")}
          />
        </Show>
      </div>
    </Page>
  );
}

// countOf is a count tile's value and unit. An error reads as one, and a read
// that succeeded without the number (a caller short of the permission behind
// it) says what it lacks; a real zero stays a zero.
function countOf(failed: boolean, count: number | undefined, unit: string, missing = "could not be read") {
  if (failed) return { value: "error", unit: "could not be read", tone: "text-error" };
  if (count === undefined) return { value: "-", unit: missing };
  return { value: String(count), unit, tone: "text-primary" };
}

function Stat(props: { label: string; value: string; unit: string; tone?: string; testid?: string; onClick?: () => void }) {
  // A clickable stat renders as a real <button> (keyboard-operable); a static one
  // stays a plain div.
  return (
    <Dynamic
      component={props.onClick ? "button" : "div"}
      type={props.onClick ? "button" : undefined}
      class="card w-full border border-base-300 bg-base-200 text-left"
      classList={{ "cursor-pointer hover:border-base-content/20": !!props.onClick }}
      onClick={props.onClick}
      data-testid={props.testid}
    >
      <div class="card-body gap-1 p-5">
        <div class="eyebrow">{props.label}</div>
        <div class="tnum text-3xl font-semibold leading-none" classList={{ [props.tone ?? ""]: !!props.tone, "text-faint": !props.tone }}>{props.value}</div>
        <div class="text-xs text-faint">{props.unit}</div>
      </div>
    </Dynamic>
  );
}

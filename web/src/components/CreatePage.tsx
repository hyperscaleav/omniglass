import { Show, createMemo } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { useNavigate } from "../lib/base";
import Button from "./Button";
import FormActionBar from "./FormActionBar";
import { EntityCreateForm } from "./EntityForm";
import { CreateModeChoice, useTemplateChoice } from "./TemplateCreate";
import SystemFromStandardForm from "./SystemFromStandardForm";
import { FormActionsContext, createFormActions } from "../lib/formactions";
import { locationsQuery } from "../lib/locations";
import { useRead } from "../lib/read";
import { entityLabel } from "../lib/entities";
import { pushToast } from "../lib/toast";
import { whenGone } from "../lib/leave_guard";

const KIND_NOUN = { location: "Location", system: "System", component: "Component" } as const;

// CreatePage is /<kind>s/create for the fleet kinds: the one form, empty, on
// its own address (#826), with Explore as the way back since the outline is
// where every location, system and component is listed (#861). ?under= prefills
// placement, which is how a row's + creates where the operator stands, and it
// is also where the way back leads and what it is called (#2465). Saving hands
// off to the new row's Overview with a "created" notice: the operator made it,
// so the next thing they want is to see it, not to be dropped into its editor.
//
// A system has a second way in (#1329, ADR-3287): from scratch, the default,
// or from a standard, a product per slot, carrying ?under= as its default
// location. A location and a component have only the scratch form (location
// and component templates retired). The From a standard face binds a form
// slot, so the page hosts one and draws its rail inline, as the scratch form
// draws its own.
export default function CreatePage(props: { kind: "location" | "system" | "component" }) {
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const under = () => (Array.isArray(params.under) ? params.under[0] : params.under) || undefined;
  // Back goes to the place the operator pressed + on, and says so; with no
  // place named it is the outline, which lists everything.
  const locations = useRead(locationsQuery, () => !!under() && ([] as const));
  const origin = createMemo(() => {
    const id = under();
    const place = id ? (locations.data ?? []).find((l) => l.id === id || l.name === id) : undefined;
    return place ? { href: `/locations/${encodeURIComponent(place.id)}`, label: entityLabel(place) } : { href: "/explore", label: "Explore" };
  });
  const back = () => navigate(origin().href);
  const choice = useTemplateChoice(props.kind === "system" ? "standard" : undefined);
  const actions = createFormActions();
  // A create can land after the person left: it says so and moves nobody (#4180).
  const gone = whenGone();
  const landed = (href: string) => !gone() && navigate(href);
  return (
    <section class="fade-in flex max-w-3xl flex-col gap-4">
      <Button reads class="flex-none self-start" onClick={back}>{"←"} {origin().label}</Button>
      <div class="card border border-base-300 bg-base-200 og-pad flex flex-col gap-5">
        <Show when={choice.offered()}>
          <CreateModeChoice mode={choice.mode()} onChange={choice.setMode} second={choice.second} />
        </Show>
        <Show
          when={choice.mode() !== "scratch"}
          fallback={
            <EntityCreateForm
              kind={props.kind}
              under={under()}
              onCreated={(created) => {
                const href = `/${props.kind}s/${encodeURIComponent(created.id)}`;
                const away = gone();
                pushToast({ tone: "success", title: `${KIND_NOUN[props.kind]} created.`, action: away ? { label: "Open", reads: true, onClick: () => navigate(href) } : undefined });
                landed(href);
              }}
              onCancel={back}
            />
          }
        >
          <div class="flex flex-col gap-5">
            <h2 class="text-lg font-semibold tracking-tight">New system from a standard</h2>
            <FormActionsContext value={actions}>
              <SystemFromStandardForm location={under()} onDone={landed} onCancel={back} />
              <FormActionBar actions={actions} inline />
            </FormActionsContext>
          </div>
        </Show>
      </div>
    </section>
  );
}

import { Show, type ParentComponent, createMemo } from "solid-js";
import { useLocation } from "@solidjs/router";
import { useMe } from "../lib/auth";
import { navAllow, routeAllowed, routeFleet, routeNeeds, sectionLabel } from "../lib/nav";
import DeniedPage from "./DeniedPage";

// RouteGuard blocks a direct hit on a route the caller cannot read. Route access
// is derived from the same nav permission map that hides the sidebar button
// (routeTokens), so the two never diverge: a tab you cannot see is a URL you
// cannot reach. An ungated route (Home, Profile, the not-yet-built stubs) is
// always allowed. On a denied route it renders the denied face (DeniedPage, #2442):
// the section, the permission it needs, and the way back. It used to redirect to
// Home, which dropped the person there with no word.
//
// This is UX and defence-in-depth, not the security boundary: the server gates
// every route and injects scope on every query, so it already refuses. The guard
// stops the console from rendering a page the caller cannot use and, under
// impersonation, from painting the previous user's cached rows before the
// refetch is refused. It renders inside AuthGuard's authenticated Show, so
// me.data is set here; the loading gap is AuthGuard's to cover. This guard's
// own read of the caller answers a moment after it mounts, so it renders
// nothing until then: the page must not mount (and ask the server for its
// list) before the guard knows whether it may.
export const RouteGuard: ParentComponent = (props) => {
  const me = useMe();
  const location = useLocation();

  const allowed = createMemo(() => {
    const m = me.data;
    if (!m) return true; // signed out; AuthGuard redirects
    return routeAllowed(location.pathname, navAllow(m));
  });

  return (
    <Show when={!me.isPending}>
      <Show
        when={allowed()}
        fallback={<DeniedPage section={sectionLabel(location.pathname) || "this page"} needs={routeNeeds(location.pathname)} fleet={routeFleet(location.pathname)} />}
      >
        {props.children}
      </Show>
    </Show>
  );
};

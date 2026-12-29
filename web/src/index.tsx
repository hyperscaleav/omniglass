/* @refresh reload */
import { type ParentComponent } from "solid-js";
import { render } from "@solidjs/web";
import { createRouter } from "@solidjs/router";
import "./app.css";
import { setPageOverHandler, setUnauthorizedHandler, clearToken } from "./api/client";
import { meQuery } from "./lib/auth";
import { forgetImpersonation, pageOver } from "./lib/impersonation";
import { setRead } from "./lib/read";
import App from "./App";
import AppRoot from "./components/AppRoot";
import { AuthGuard } from "./components/AuthGuard";
import { RouteGuard } from "./components/RouteGuard";
import CatalogShell from "./components/CatalogShell";
import { buildRouteTable } from "./routeTable";
import { BASE } from "./lib/base";

const root = document.getElementById("root");
if (!root) throw new Error("missing #root element");

// When a protected request 401s, the session has ended (expired, reset, or locked
// out): drop any stale bearer and null the cached user so the AuthGuard
// redirects to /login on the spot, carrying the current path to return to.
setUnauthorizedHandler(() => {
  clearToken();
  forgetImpersonation();
  setRead(meQuery, [], null);
});
// A View as or Act as session that ended goes back to the person's own view.
setPageOverHandler(pageOver);

// ProtectedShell gates the console: AuthGuard intercepts /auth/me and redirects
// unauthenticated callers to /login; App renders the rail + top bar around the
// page. Login is a sibling route outside the shell.
const ProtectedShell: ParentComponent = (props) => (
  <AuthGuard>
    <App>
      <RouteGuard>{props.children}</RouteGuard>
    </App>
  </AuthGuard>
);

// The router renders FROM the route manifest (#760): every route in the table is a
// manifest entry resolved through the PAGES registry, so a route cannot be added
// without the entry the e2e smoke spec drives from. The manifest documents each
// route's shape (the :id details, the stubs, the catalog layout); the guard test
// (route-manifest-guard.test.ts) pins catalog completeness and the stub lists.
// The Catalog area stays a layout route: CatalogShell draws the subrail around
// each catalog's own page while the URL stays canonical (/products, /metrics,
// ...); each page keeps its own route-guard gate.
const Router = createRouter({
  routes: buildRouteTable({ protectedShell: ProtectedShell, catalogShell: CatalogShell }),
  base: BASE,
});

render(() => <Router>{(props) => <AppRoot>{props.children}</AppRoot>}</Router>, root);

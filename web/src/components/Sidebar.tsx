import { For, Show, createMemo } from "solid-js";
import { useLinkState, useLocation } from "@solidjs/router";
import { useRead } from "../lib/read";
import { navItems, filterNav, filterWhen, navAllow, type NavItem } from "../lib/nav";
import { simulationQuery, sidebarPollMs, simulatorConnected } from "../lib/simulation";
import { useMe, useLogout, can, myAvatarQuery, SIGN_OUT_UNFINISHED } from "../lib/auth";
import { toast } from "../lib/toast";
import { useShowcase } from "../lib/authStatus";
import { userName } from "../lib/users";
import { PanelLeft, LogOut } from "./icons";
import { BrandMark, Wordmark } from "./Brand";
import Button from "./Button";
import Tooltip from "./ui/Tooltip";
import { useNavigate, withBase } from "../lib/base";

// The navigation rail: a daisyUI `menu` with collapsible clusters, the brand
// lockup, a collapse toggle, and an identity footer. Routing and active state go
// through the Solid router (plain `<a>`, active from useLinkState), styled by
// daisyUI.
const BASE = "/web";

// Important, because daisyUI's own focus rule is the more specific one.
const FOCUS_RING =
  "[&_:is(a,summary):focus-visible]:outline-solid! [&_:is(a,summary):focus-visible]:outline-2! [&_:is(a,summary):focus-visible]:-outline-offset-2! [&_:is(a,summary):focus-visible]:outline-primary!";

export default function Sidebar(props: { collapsed: boolean; onToggle: () => void; drawer?: boolean }) {
  const location = useLocation();
  const navigate = useNavigate();
  const me = useMe();
  const logout = useLogout();
  // The identity footer shows the caller's own picture when set (fetched via the
  // self route, so a scoped viewer who cannot read others' avatars still sees their
  // own), falling back to initials. Reacting to has_avatar keeps it in step with an
  // upload or removal on the profile page.
  const avatar = useRead(myAvatarQuery, () => (me.data?.person?.has_avatar ?? false) && ([] as const));
  const avatarUrl = () => avatar.data ?? null;
  const rel = () => {
    const p = location.pathname.startsWith(BASE) ? location.pathname.slice(BASE.length) : location.pathname;
    return p === "" ? "/" : p;
  };
  const ident = () => {
    const m = me.data;
    if (!m) return { name: "—", role: "" };
    // The one user rule (lib/users), so setting a label updates
    // the label here, the initials avatar below, and the admin directory alike.
    const name = userName({ person: m.person, machine: m.machine, kind: m.user.kind });
    // Every role held, once each, in grant order. Roles have no single ranking
    // (operator and deploy both inherit viewer, neither above the other), so the
    // card lists them rather than guess a broadest one.
    const roles = [...new Set(m.grants.map((g) => g.role))];
    return { name, role: roles.length ? roles.join(", ") : m.user.kind };
  };
  // The tabs this user may see: the ungated ones (Home, Explore, Learn, and
  // the still-stubbed sections) plus those whose required permission it holds (a
  // bare <resource>:read, or an explicit tier like audit:read:admin).
  // The Simulation door also waits on a simulator being connected (#890): the
  // rail asks every SIDEBAR_POLL_MS while one is, backing off to
  // SIDEBAR_IDLE_POLL_MS while none is, and the page, sharing the key, asks
  // faster while it is open. A user who cannot read simulation never asks.
  // A showcase (#3225) hides the door, so it does not ask either.
  const showcase = useShowcase();
  const sim = useRead(simulationQuery, () => can(me.data, "simulation", "read") && !showcase() && ([] as const), {
    refetchInterval: sidebarPollMs,
    retry: false,
  });
  const items = createMemo(() =>
    filterWhen(filterNav(navItems, navAllow(me.data)), (c) => c === "simulator" && simulatorConnected(me.data, sim.data, showcase())),
  );

  return (
    <aside
      class={["flex flex-none flex-col border-r border-base-300 bg-base-200 transition-[width] duration-200", { "w-16": props.collapsed, "w-60": !props.collapsed, "h-full max-w-[85vw]": props.drawer }]}
    >
      {/* The brand mark stays in this h-14 row in both states (vertically centered,
          horizontally centered when collapsed to match the nav icons): collapsing
          only drops the wordmark, never moves the mark. The toggle moves to its own
          row below when collapsed, since the mark and toggle cannot share the w-16. */}
      <div class={["flex h-14 items-center gap-2", { "justify-center": props.collapsed, "justify-between px-4 pr-2": !props.collapsed }]}>
        <Show when={!props.collapsed} fallback={<BrandMark />}><Lockup /></Show>
        <Show when={!props.collapsed}>
          <Button reads square icon={PanelLeft} onClick={props.onToggle} title={props.drawer ? "Close navigation" : "Collapse"} label={props.drawer ? "Close navigation" : "Toggle sidebar"} class="text-faint" />
        </Show>
      </div>
      <Show when={props.collapsed}>
        <div class="flex justify-center pb-1">
          <Button reads square icon={PanelLeft} onClick={props.onToggle} title="Expand" label="Toggle sidebar" class="text-faint" />
        </div>
      </Show>

      {/* daisyUI's menu turns a focused row's outline off and paints only the hover
          tint, so a keyboard user loses their place (#3940). The ring goes back on,
          drawn inside the row so the scrolling list never clips it. */}
      <ul class={`menu min-h-0 w-full flex-1 flex-nowrap gap-0.5 overflow-y-auto [&_li>*]:rounded-field ${FOCUS_RING}`}>
        <For each={items()}>
          {(item) => (
            <Show when={item.children} fallback={<Leaf item={item} collapsed={props.collapsed} />}>
              <Group item={item} rel={rel()} collapsed={props.collapsed} />
            </Show>
          )}
        </For>
      </ul>

      <div class="border-t border-base-300 p-3">
        <div class={["flex items-center gap-2.5", { "justify-center": props.collapsed }]}>
          <Tooltip as="a"
            href={withBase("/profile")}
            class={["flex min-w-0 items-center gap-2.5 rounded-field hover:bg-base-300", { "flex-1 p-1 -m-1": !props.collapsed }]}
            data-testid="user-chip"
            content="Your profile"
          >
            <Show
              when={avatarUrl()}
              fallback={
                <div class="avatar avatar-placeholder">
                  <div class="w-7 rounded-full bg-linear-to-br from-primary to-info text-primary-content">
                    <span class="font-data text-[11px] font-bold uppercase">{ident().name.slice(0, 2)}</span>
                  </div>
                </div>
              }
            >
              <div class="avatar">
                <div class="w-7 rounded-full">
                  <img src={avatarUrl()!} alt="Your profile picture" />
                </div>
              </div>
            </Show>
            <Show when={!props.collapsed}>
              <div class="min-w-0 flex-1 leading-tight">
                <div class="truncate font-data text-xs font-semibold">{ident().name}</div>
                <div data-testid="identity-role" class="text-[11px] capitalize text-faint">{ident().role}</div>
              </div>
            </Show>
          </Tooltip>
          <Show when={!props.collapsed}>
            <Button reads
              square
              icon={LogOut}
              title="Sign out"
              label="Sign out"
              class="flex-none text-faint"
              onClick={async () => {
                if (await logout()) navigate("/login");
                else toast.error(SIGN_OUT_UNFINISHED.title, { body: () => SIGN_OUT_UNFINISHED.body });
              }}
            />
          </Show>
        </div>
      </div>
    </aside>
  );
}

function Leaf(props: { item: NavItem; collapsed: boolean }) {
  const link = useLinkState(() => withBase(props.item.path!), { end: props.item.path === "/" });
  const Icon = props.item.icon;
  return (
    <li>
      <a
        href={withBase(props.item.path!)}
        class={["gap-3", { "menu-active": link.active(), "tooltip tooltip-right justify-center": props.collapsed }]}
        data-tip={props.collapsed ? props.item.label : undefined}
      >
        <Icon size={17} />
        <Show when={!props.collapsed}>
          <span class="flex-1 truncate">{props.item.label}</span>
        </Show>
      </a>
    </li>
  );
}

function Group(props: { item: NavItem; rel: string; collapsed: boolean }) {
  const Icon = props.item.icon;
  // Children are already permission-filtered by filterNav upstream.
  const children = () => props.item.children ?? [];
  const childActive = () => children().some((c) => props.rel === c.path);
  return (
    <Show
      when={!props.collapsed}
      fallback={
        <li>
          <a href={withBase(children()[0].path)} class={["tooltip tooltip-right justify-center", { "menu-active": childActive() }]} data-tip={props.item.label}>
            <Icon size={17} />
          </a>
        </li>
      }
    >
      <li>
        <details open>
          <summary class="gap-3"><Icon size={17} />{props.item.label}</summary>
          {/* Keep the submenu guide line dropping straight down the icon column
              (the margin positions daisyUI's ::before rule under the icon center),
              and pad so child labels land on the parent-label rail at 49px. */}
          <ul class="ms-5 ps-2.25">
            <For each={children()}>
              {(c, i) => {
                const link = useLinkState(() => withBase(c.path));
                return (
                <>
                  {/* A non-folding section header (daisyUI menu-title) opens each
                      run of children sharing a section. Children arrive already
                      permission-filtered, so a section whose entries are all
                      hidden renders no header either. */}
                  <Show when={c.section && c.section !== children()[i() - 1]?.section}>
                    <li class="menu-title px-2 pb-0.5 pt-2 text-[10.5px] uppercase tracking-wider">{c.section}</li>
                  </Show>
                  <li>
                    <a href={withBase(c.path)} class={{ "menu-active": link.active() }}>
                      <span class="flex-1 truncate">{c.label}</span>
                    </a>
                  </li>
                </>
                );
              }}
            </For>
          </ul>
        </details>
      </li>
    </Show>
  );
}

function Lockup() {
  return (
    <div class="flex min-w-0 items-center gap-2.5">
      <BrandMark />
      <Wordmark class="text-lg" />
    </div>
  );
}

import { type ParentComponent, Show, createMemo, createSignal, createEffect, onCleanup } from "solid-js";
import { useLocation } from "@solidjs/router";
import { pageHere, pageHeader, pendingTriage } from "./lib/handover";
import Sidebar from "./components/Sidebar";
import ModalDialog, { DialogHeading } from "./components/ui/ModalDialog";
import TopBar from "./components/TopBar";
import CommandPalette from "./components/CommandPalette";
import { SendCommandHost } from "./components/SendCommandButton";
import { Toaster } from "./components/ui/Toast";
import { modalSaving } from "./lib/leave_guard";
import OmnibotPanel from "./components/OmnibotPanel";
import { can, useMe } from "./lib/auth";
import { sectionLabel, sectionTrail } from "./lib/nav";
import { useTheme, applyTheme, themeFromMe } from "./lib/theme";
import { useSettingsMe } from "./lib/settings";
import { createPhone } from "./lib/viewport";

// App is the authenticated shell (the data-app-shell root, which an open blade
// makes inert; AppRoot gives it the viewport below the banner strips, and <main>
// is the scroll region): the nav rail, the top bar, the routed
// page, the global ⌘K command palette, omnibot's panel (#1167, for a person who
// may run it, from the top bar, the palette or an alarm's troubleshoot button), and the toasts any surface raises. It
// owns the rail collapse state (a column at md and up, a drawer below it, #1879), the theme effect (mirrors the mode onto
// <html>), and the ⌘K keybinding.
const App: ParentComponent = (props) => {
  const location = useLocation();
  // The top bar is the one header row (#2575): the trail is the group and section,
  // the title is the Page's own, else the last segment of the label.
  const section = createMemo(() => sectionTrail(location.pathname));
  const title = createMemo(() => pageHeader()?.title ?? sectionLabel(location.pathname).split(" · ").pop());
  const theme = useTheme();
  // The effective theme comes from the settings engine (/settings/me). Until it
  // resolves (or for a value it does not carry), the dark-only default holds.
  const settingsMe = useSettingsMe();

  const [collapsed, setCollapsed] = createSignal(localStorage.getItem("og-collapsed") === "1");
  // Below the phone breakpoint the rail is a drawer the top bar opens (it always
  // shows expanded there; the persisted collapse choice is the wide-screen one),
  // and a navigation closes it.
  const phone = createPhone();
  const [navOpen, setNavOpen] = createSignal(false);
  createEffect(
    () => location.pathname,
    () => {
      setNavOpen(false);
    },
    { defer: true },
  );
  createEffect(phone, (isPhone) => {
    if (!isPhone) setNavOpen(false);
  });
  const [paletteOpen, setPaletteOpen] = createSignal(false);
  const [omnibotOpen, setOmnibotOpen] = createSignal(false);
  const [omnibotPrompt, setOmnibotPrompt] = createSignal<string>();
  const me = useMe();
  const mayAsk = () => can(me.data, "assistant", "use");
  const openOmnibot = (prompt?: string) => {
    setOmnibotPrompt(prompt || undefined);
    setOmnibotOpen(true);
  };

  // An alarm's troubleshoot button (#2164) asks for a triage; the panel runs
  // it once open.
  createEffect(
    () => Boolean(pendingTriage() && mayAsk()),
    (asked) => {
      if (asked) setOmnibotOpen(true);
    },
  );

  createEffect(
    () => {
      const me = settingsMe.data;
      return me ? themeFromMe(me) : theme();
    },
    (mode) => applyTheme(mode),
  );
  createEffect(collapsed, (isCollapsed) => localStorage.setItem("og-collapsed", isCollapsed ? "1" : "0"));

  // Global ⌘K / Ctrl-K toggles the command palette.
  const onKey = (e: KeyboardEvent) => {
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
      e.preventDefault();
      // Nothing navigates out from under a save a drawer or blade is making (#4180).
      if (!modalSaving()) setPaletteOpen((o) => !o);
    }
  };
  window.addEventListener("keydown", onKey);
  onCleanup(() => window.removeEventListener("keydown", onKey));

  return (
    <>
    <div data-app-shell class="flex min-h-0 flex-1 bg-base-100">
      <Show when={!phone()}>
        <Sidebar collapsed={collapsed()} onToggle={() => setCollapsed(!collapsed())} />
      </Show>
      <div class="flex min-w-0 flex-1 flex-col">
        <TopBar onOpenNav={phone() ? () => setNavOpen(true) : undefined} section={section()} title={title()} hint={pageHeader()?.hint} trail={pageHeader()?.trail} kind={pageHeader()?.kind} onOpenPalette={() => setPaletteOpen(true)} onOpenOmnibot={mayAsk() ? () => openOmnibot() : undefined} />
        <main id="scroll-main" class="mx-auto w-full max-w-330 flex-1 overflow-y-auto px-4 pb-16 pt-5 md:px-8 md:pt-7">
          {props.children}
        </main>
      </div>
    </div>
    <Show when={phone()}>
      <ModalDialog open={navOpen()} onClose={() => setNavOpen(false)} class="fixed inset-y-0 left-0 z-60 flex outline-none" initialFocus={(panel) => panel.querySelector<HTMLElement>("ul a")}>
        <DialogHeading class="sr-only">Navigation</DialogHeading>
        <Sidebar drawer collapsed={false} onToggle={() => setNavOpen(false)} />
      </ModalDialog>
    </Show>
    <CommandPalette open={paletteOpen()} onClose={() => setPaletteOpen(false)} onAsk={openOmnibot} />
    <Show when={mayAsk()}>
      <OmnibotPanel open={omnibotOpen()} onClose={() => setOmnibotOpen(false)} prompt={omnibotPrompt()} page={pageHere(location.pathname, location.search)} />
    </Show>
    <SendCommandHost />
    <Toaster />
    </>
  );
};

export default App;

import { Show } from "solid-js";
import { useLinkState } from "@solidjs/router";
import { Bell } from "./icons";
import { can, useMe } from "../lib/auth";
import { badgeText, useUnreadCount } from "../lib/inbox";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";

// InboxIndicator is the shell's door to the console inbox (#1355): a bell in
// the top bar with the unread count on it, linking to /inbox. The count polls
// (lib/inbox INBOX_POLL_MS) and refreshes the moment an entry is marked read
// anywhere, since every inbox read shares one cache prefix. A user who
// cannot read notifications gets no bell at all, so nothing asks a route the
// server would refuse.
export default function InboxIndicator() {
  const me = useMe();
  const count = useUnreadCount();
  const text = () => badgeText(count.data);
  const name = () => (text() ? `Inbox, ${count.data} unread` : "Inbox");
  const link = useLinkState(() => withBase("/inbox"));
  return (
    <Show when={can(me.data, "notification", "read")}>
      <Tooltip as="a" through
        href={withBase("/inbox")}
        class={`relative inline-flex h-8 w-8 flex-none items-center justify-center rounded-field text-muted transition-colors hover:bg-base-200 hover:text-base-content focus-visible:outline-2 focus-visible:outline-primary${link.active() ? " bg-base-200 text-base-content" : ""}`}
        content={name()}
        aria-label={name()}
        data-testid="inbox-indicator"
      >
        <Bell size={17} />
        <Show when={text()}>
          <span
            class="badge badge-xs badge-primary absolute -right-1.5 -top-1 h-4 min-w-4 px-1 font-data text-[10px] font-semibold tnum"
            aria-hidden="true"
            data-testid="inbox-unread"
          >
            {text()}
          </span>
        </Show>
      </Tooltip>
    </Show>
  );
}

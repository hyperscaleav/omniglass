import type { Component } from "solid-js";
import { Dynamic, type JSX } from "@solidjs/web";
import { Calendar, Monitor, Network, Plug, Server, Settings, Sliders, Speaker } from "./icons";

// The one table of the icon for each way two things are joined (#4412): a kind in the
// connection catalog, or manages, schedules or host. They differ by shape and take the
// color of the text around them. arrow says whether one end feeds the other, so a row can
// point at the one that is fed. A test holds the table to the catalog.
export const CONNECTION_ICONS: Record<string, { icon: Component<{ size?: number }>; arrow: boolean }> = {
  "power-cord": { icon: Plug, arrow: true },
  "network-link": { icon: Network, arrow: true },
  "hdmi-cable": { icon: Monitor, arrow: true },
  "speaker-wire": { icon: Speaker, arrow: true },
  // A control cable runs both ways: neither end feeds the other.
  "rs232-control": { icon: Sliders, arrow: false },
  manages: { icon: Settings, arrow: true },
  schedules: { icon: Calendar, arrow: true },
  host: { icon: Server, arrow: true },
};

export const pointsSomewhere = (way: string): boolean => !!CONNECTION_ICONS[way]?.arrow;

export default function ConnectionIcon(props: { way: string; size?: number }): JSX.Element {
  // A kind this console does not know yet still reads as something plugged in.
  return <Dynamic component={(CONNECTION_ICONS[props.way] ?? CONNECTION_ICONS["power-cord"]!).icon} size={props.size ?? 14} />;
}

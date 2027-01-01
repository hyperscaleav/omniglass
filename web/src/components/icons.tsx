import type { Component } from "solid-js";
import type { JSX } from "@solidjs/web";

// A small lucide-style icon set (stroke-based, currentColor), enough for the
// console shell and the locations views. Each icon takes an optional size.
type P = { size?: number };

const Svg = (props: { size?: number; children: JSX.Element; fill?: boolean }) => (
  <svg
    xmlns="http://www.w3.org/2000/svg"
    width={props.size ?? 18}
    height={props.size ?? 18}
    viewBox="0 0 24 24"
    fill={props.fill ? "currentColor" : "none"}
    stroke="currentColor"
    stroke-width="2"
    stroke-linecap="round"
    stroke-linejoin="round"
    style={{ flex: "none" }}
  >
    {props.children}
  </svg>
);

export const Home: Component<P> = (p) => (
  <Svg size={p.size}><path d="M3 9.5 12 3l9 6.5" /><path d="M5 10v10h14V10" /></Svg>
);
export const LayoutDashboard: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="3" width="7" height="9" rx="1" /><rect x="14" y="3" width="7" height="5" rx="1" /><rect x="14" y="12" width="7" height="9" rx="1" /><rect x="3" y="16" width="7" height="5" rx="1" /></Svg>
);
export const Bell: Component<P> = (p) => (
  <Svg size={p.size}><path d="M6 9a6 6 0 1 1 12 0c0 5 2 6 2 6H4s2-1 2-6" /><path d="M10 20a2 2 0 0 0 4 0" /></Svg>
);
export const Layers: Component<P> = (p) => (
  <Svg size={p.size}><path d="m12 3 9 5-9 5-9-5z" /><path d="m3 13 9 5 9-5" /></Svg>
);
export const Grid: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="3" width="7" height="7" rx="1" /><rect x="14" y="3" width="7" height="7" rx="1" /><rect x="3" y="14" width="7" height="7" rx="1" /><rect x="14" y="14" width="7" height="7" rx="1" /></Svg>
);
export const Compass: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="9" /><path d="m15 9-2 6-4 2 2-6z" /></Svg>
);
export const GraduationCap: Component<P> = (p) => (
  <Svg size={p.size}><path d="m12 4 10 5-10 5L2 9z" /><path d="M6 11v5c0 1 3 3 6 3s6-2 6-3v-5" /></Svg>
);
export const Settings: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="3" /><path d="M19 12a7 7 0 0 0-.1-1l2-1.5-2-3.4-2.3 1a7 7 0 0 0-1.7-1l-.3-2.6h-4l-.3 2.6a7 7 0 0 0-1.7 1l-2.3-1-2 3.4 2 1.5a7 7 0 0 0 0 2l-2 1.5 2 3.4 2.3-1a7 7 0 0 0 1.7 1l.3 2.6h4l.3-2.6a7 7 0 0 0 1.7-1l2.3 1 2-3.4-2-1.5a7 7 0 0 0 .1-1z" /></Svg>
);
export const ChevronDown: Component<P> = (p) => (
  <Svg size={p.size}><path d="m6 9 6 6 6-6" /></Svg>
);
export const PanelLeft: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="3" width="18" height="18" rx="2" /><path d="M9 3v18" /></Svg>
);
export const Moon: Component<P> = (p) => (
  <Svg size={p.size}><path d="M21 12.8A9 9 0 1 1 11.2 3 7 7 0 0 0 21 12.8" /></Svg>
);
export const Search: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="11" cy="11" r="7" /><path d="m21 21-4.3-4.3" /></Svg>
);
export const X: Component<P> = (p) => (
  <Svg size={p.size}><path d="M18 6 6 18M6 6l12 12" /></Svg>
);
export const Plus: Component<P> = (p) => (
  <Svg size={p.size}><path d="M12 5v14M5 12h14" /></Svg>
);
export const ArrowRight: Component<P> = (p) => (
  <Svg size={p.size}><path d="M5 12h14M13 6l6 6-6 6" /></Svg>
);
export const ArrowLeft: Component<P> = (p) => (
  <Svg size={p.size}><path d="M19 12H5M11 6l-6 6 6 6" /></Svg>
);
export const Calendar: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="5" width="18" height="16" rx="2" /><path d="M16 3v4M8 3v4M3 10h18" /></Svg>
);
export const MapPin: Component<P> = (p) => (
  <Svg size={p.size}><path d="M20 10c0 6-8 12-8 12s-8-6-8-12a8 8 0 0 1 16 0" /><circle cx="12" cy="10" r="3" /></Svg>
);
export const Sliders: Component<P> = (p) => (
  <Svg size={p.size}><path d="M4 6h10M18 6h2M4 12h2M10 12h10M4 18h8M16 18h4" /><circle cx="16" cy="6" r="2" /><circle cx="8" cy="12" r="2" /><circle cx="14" cy="18" r="2" /></Svg>
);
// LockOpen: the OVERRIDE action on a field the platform holds the pen on. It
// depicts what the button does (open the lock), not the state it is in, which is
// what its join sibling RotateCcw ("restore to default") does and what the
// Settings row this affordance matches has always done. The locked STATE is
// carried by the field itself (app.css's .input-locked), so there is no closed
// lock glyph: one idea, one visual language.
export const LockOpen: Component<P> = (p) => (
  <Svg size={p.size}><rect x="4" y="10" width="16" height="11" rx="2" /><path d="M8 10V7a4 4 0 0 1 7.5-2" /></Svg>
);
export const Pencil: Component<P> = (p) => (
  <Svg size={p.size}><path d="M12 20h9" /><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4z" /></Svg>
);
export const Save: Component<P> = (p) => (
  <Svg size={p.size}><path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2z" /><path d="M17 21v-8H7v8" /><path d="M7 3v5h8" /></Svg>
);
export const Trash: Component<P> = (p) => (
  <Svg size={p.size}><path d="M3 6h18M8 6V4h8v2M6 6l1 14h10l1-14" /></Svg>
);
export const Download: Component<P> = (p) => (
  <Svg size={p.size}><path d="M12 3v12" /><path d="m7 12 5 5 5-5" /><path d="M5 21h14" /></Svg>
);
export const MoreHorizontal: Component<P> = (p) => (
  <Svg size={p.size} fill><circle cx="5" cy="12" r="1.6" /><circle cx="12" cy="12" r="1.6" /><circle cx="19" cy="12" r="1.6" /></Svg>
);
export const Ban: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="9" /><path d="m5.6 5.6 12.8 12.8" /></Svg>
);
export const Eye: Component<P> = (p) => (
  <Svg size={p.size}><path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7S2 12 2 12z" /><circle cx="12" cy="12" r="3" /></Svg>
);
export const Key: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="7.5" cy="15.5" r="4.5" /><path d="M10.7 12.3 20 3" /><path d="m17 6 2 2" /><path d="m14 9 2 2" /></Svg>
);
// Bot is omnibot (#1167).
export const Bot: Component<P> = (p) => (
  <Svg size={p.size}><path d="M12 8V4H8" /><rect width="16" height="12" x="4" y="8" rx="2" /><path d="M2 14h2" /><path d="M20 14h2" /><path d="M15 13v2" /><path d="M9 13v2" /></Svg>
);
// ShieldCheck is trusting a key (#1078): a decision about who the outpost may
// talk to, not a retry.
export const ShieldCheck: Component<P> = (p) => (
  <Svg size={p.size}><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z" /><path d="m9 12 2 2 4-4" /></Svg>
);
export const EyeOff: Component<P> = (p) => (
  <Svg size={p.size}><path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c6.5 0 10 8 10 8a13.2 13.2 0 0 1-1.67 2.68" /><path d="M6.61 6.61A13.5 13.5 0 0 0 2 12s3.5 8 10 8a9.1 9.1 0 0 0 5.39-1.61" /><line x1="2" y1="2" x2="22" y2="22" /></Svg>
);
export const Copy: Component<P> = (p) => (
  <Svg size={p.size}><rect x="9" y="9" width="13" height="13" rx="2" /><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" /></Svg>
);
export const RefreshCw: Component<P> = (p) => (
  <Svg size={p.size}><path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" /><path d="M3 3v5h5" /><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16" /><path d="M21 21v-5h-5" /></Svg>
);
export const Mask: Component<P> = (p) => (
  <Svg size={p.size}><path d="M4 6a2 2 0 0 0-2 2v4a5 5 0 0 0 5 5 8 8 0 0 0 5-2 8 8 0 0 0 5 2 5 5 0 0 0 5-5V8a2 2 0 0 0-2-2h-3a8 8 0 0 0-5 2 8 8 0 0 0-5-2z" /><path d="M6 11c1.5 0 2.5.5 3 2" /><path d="M18 11c-1.5 0-2.5.5-3 2" /></Svg>
);
export const RotateCcw: Component<P> = (p) => (
  <Svg size={p.size}><path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" /><path d="M3 3v5h5" /></Svg>
);
export const ChevronRight: Component<P> = (p) => (
  <Svg size={p.size}><path d="m9 6 6 6-6 6" /></Svg>
);
export const ChevronLeft: Component<P> = (p) => (
  <Svg size={p.size}><path d="m15 18-6-6 6-6" /></Svg>
);
export const ArrowUpRight: Component<P> = (p) => (
  <Svg size={p.size}><path d="M7 17 17 7" /><path d="M7 7h10v10" /></Svg>
);
export const Maximize: Component<P> = (p) => (
  <Svg size={p.size}><path d="M8 3H5a2 2 0 0 0-2 2v3" /><path d="M21 8V5a2 2 0 0 0-2-2h-3" /><path d="M3 16v3a2 2 0 0 0 2 2h3" /><path d="M16 21h3a2 2 0 0 0 2-2v-3" /></Svg>
);
export const Check: Component<P> = (p) => (
  <Svg size={p.size}><path d="m20 6-11 11-5-5" /></Svg>
);
export const Server: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="4" width="18" height="7" rx="1.5" /><rect x="3" y="13" width="18" height="7" rx="1.5" /><path d="M7 7.5h.01M7 16.5h.01" /></Svg>
);
// A lab flask: the simulated fleet (#890).
export const FlaskConical: Component<P> = (p) => (
  <Svg size={p.size}><path d="M10 2v7.3" /><path d="M14 9.3V2" /><path d="M8.5 2h7" /><path d="M14 9.3a6.5 6.5 0 1 1-4 0" /><path d="M5.5 16h13" /></Svg>
);
// A bolt: fire one operation at a simulated component.
export const Zap: Component<P> = (p) => (
  <Svg size={p.size}><path d="M13 2 4 14h7l-1 8 9-12h-7z" /></Svg>
);
// A plug: a simulated component's link, unplugged or degraded.
export const Plug: Component<P> = (p) => (
  <Svg size={p.size}><path d="M12 22v-5" /><path d="M9 8V2" /><path d="M15 8V2" /><path d="M18 8v5a4 4 0 0 1-4 4h-4a4 4 0 0 1-4-4V8z" /></Svg>
);
export const Columns: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="3" width="18" height="18" rx="2" /><path d="M12 3v18" /></Svg>
);
export const Rows: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="3" width="18" height="18" rx="2" /><path d="M3 12h18" /></Svg>
);
export const ListTree: Component<P> = (p) => (
  <Svg size={p.size}><path d="M21 12h-8" /><path d="M21 6H8" /><path d="M21 18h-8" /><path d="M3 6v4a2 2 0 0 0 2 2h3" /><path d="M3 10v6a2 2 0 0 0 2 2h3" /></Svg>
);
export const ChevronsUpDown: Component<P> = (p) => (
  <Svg size={p.size}><path d="m7 15 5 5 5-5" /><path d="m7 9 5-5 5 5" /></Svg>
);
export const ChevronsDownUp: Component<P> = (p) => (
  <Svg size={p.size}><path d="m7 20 5-5 5 5" /><path d="m7 4 5 5 5-5" /></Svg>
);
export const GripVertical: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="9" cy="5" r="1" /><circle cx="9" cy="12" r="1" /><circle cx="9" cy="19" r="1" /><circle cx="15" cy="5" r="1" /><circle cx="15" cy="12" r="1" /><circle cx="15" cy="19" r="1" /></Svg>
);
export const Clock: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="9" /><path d="M12 7v5l3 2" /></Svg>
);
export const LogOut: Component<P> = (p) => (
  <Svg size={p.size}><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" /><path d="M16 17l5-5-5-5" /><path d="M21 12H9" /></Svg>
);
export const CircleHelp: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="10" /><path d="M9.1 9a3 3 0 0 1 5.8 1c0 2-3 3-3 3" /><path d="M12 17h.01" /></Svg>
);
export const Info: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="10" /><path d="M12 16v-4" /><path d="M12 8h.01" /></Svg>
);
// Health glyphs: one shape per health, so healthy / degraded / outage reads
// without relying on the badge hue alone.
export const CircleCheck: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="9" /><path d="m8.5 12.2 2.4 2.4 4.6-4.8" /></Svg>
);
export const TriangleAlert: Component<P> = (p) => (
  <Svg size={p.size}><path d="M10.3 3.9 1.9 18a2 2 0 0 0 1.7 3h16.8a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0Z" /><path d="M12 9v4" /><path d="M12 17h.01" /></Svg>
);
export const OctagonX: Component<P> = (p) => (
  <Svg size={p.size}><path d="M8.6 2.6h6.8l4.8 4.8v6.8l-4.8 4.8H8.6l-4.8-4.8V7.4z" /><path d="m9.5 9.5 5 5M14.5 9.5l-5 5" /></Svg>
);
// CircleDashed is the incomplete health: the outline of a thing that is not
// there yet. Dashed rather than solid on purpose, so a commissioning gap reads
// as unfinished rather than broken even in greyscale, where its indigo cannot
// help. The dash array is on the element because the shared Svg wrapper sets
// only the stroke properties every other icon needs.
export const CircleDashed: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="12" cy="12" r="9" stroke-dasharray="3.6 3.2" /></Svg>
);
// WifiOff is a simulated component whose simulator stopped reporting: the link
// is gone, which is not the same as the component failing (OctagonX).
export const WifiOff: Component<P> = (p) => (
  <Svg size={p.size}><path d="M12 20h.01" /><path d="M8.5 16.43a5 5 0 0 1 7 0" /><path d="M5 12.86a10 10 0 0 1 5.17-2.69" /><path d="M19 12.86a10 10 0 0 0-2-1.52" /><path d="M2 8.82a15 15 0 0 1 4.18-2.64" /><path d="M22 8.82a15 15 0 0 0-11.29-3.76" /><path d="m2 2 20 20" /></Svg>
);
export const Siren: Component<P> = (p) => (
  <Svg size={p.size}><path d="M7 18v-6a5 5 0 0 1 10 0v6" /><path d="M3 21h18" /><path d="M12 2v1M4.5 5.5l.7.7M19.5 5.5l-.7.7" /></Svg>
);

// Location-type glyphs: the leading icon a location wears in the tree, resolved from
// its location_type's icon key (see resolveIcon below).
export const Landmark: Component<P> = (p) => (
  <Svg size={p.size}><path d="M3 22h18" /><path d="m12 2 9 5H3z" /><path d="M6 10v8M10 10v8M14 10v8M18 10v8" /></Svg>
);
export const Building: Component<P> = (p) => (
  <Svg size={p.size}><rect x="5" y="2" width="14" height="20" rx="1.5" /><path d="M9 22v-4h6v4" /><path d="M9 6h.01M12 6h.01M15 6h.01M9 10h.01M12 10h.01M15 10h.01M9 14h.01M12 14h.01M15 14h.01" /></Svg>
);
export const DoorOpen: Component<P> = (p) => (
  <Svg size={p.size}><path d="M13 4h3a2 2 0 0 1 2 2v14" /><path d="M2 20h3M13 20h9" /><path d="M13 4.5 5 6v14l8 1.5z" /><path d="M10 12v.01" /></Svg>
);

// Component type glyphs: the leading icon a component_type wears (the seeded
// tree's icon keys, internal/seed/component_types.yaml), resolved the same
// way a location_type's icon is (see resolveIcon below).
export const Monitor: Component<P> = (p) => (
  <Svg size={p.size}><rect x="2" y="4" width="20" height="13" rx="1.5" /><path d="M8 21h8M12 17v4" /></Svg>
);
export const Projector: Component<P> = (p) => (
  <Svg size={p.size}><rect x="2" y="7" width="16" height="10" rx="1.5" /><circle cx="7" cy="12" r="2.2" /><path d="M13 10h.01" /><path d="M18 10.5 22 8v8l-4-2.5" /></Svg>
);
export const Tv: Component<P> = (p) => (
  <Svg size={p.size}><rect x="2" y="6" width="20" height="14" rx="1.5" /><path d="M8 3h8M9 6l3-3 3 3" /></Svg>
);
export const Shuffle: Component<P> = (p) => (
  <Svg size={p.size}><path d="M3 6h3.5l9 12H21M14.5 6H21M18 3l3 3-3 3M18 18l3 3-3 3M3 18h3.5l3.5-4.7" /></Svg>
);
export const Video: Component<P> = (p) => (
  <Svg size={p.size}><rect x="2" y="6" width="13" height="12" rx="1.5" /><path d="m15 10 6-3.5v11L15 14" /></Svg>
);
export const Cpu: Component<P> = (p) => (
  <Svg size={p.size}><rect x="6" y="6" width="12" height="12" rx="1.5" /><rect x="9" y="9" width="6" height="6" /><path d="M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3" /></Svg>
);
export const Speaker: Component<P> = (p) => (
  <Svg size={p.size}><rect x="4" y="2" width="16" height="20" rx="2" /><circle cx="12" cy="15" r="4" /><path d="M12 14.5v1" /><path d="M12 6h.01" /></Svg>
);
export const Mic: Component<P> = (p) => (
  <Svg size={p.size}><rect x="9" y="2" width="6" height="12" rx="3" /><path d="M5 10a7 7 0 0 0 14 0" /><path d="M12 17v4M9 21h6" /></Svg>
);
export const Camera: Component<P> = (p) => (
  <Svg size={p.size}><path d="M4 8h3l2-2h6l2 2h3a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V9a1 1 0 0 1 1-1z" /><circle cx="12" cy="14" r="3.5" /></Svg>
);
export const Touchpad: Component<P> = (p) => (
  <Svg size={p.size}><rect x="3" y="4" width="18" height="16" rx="2" /><path d="M3 14h18M12 14v6" /></Svg>
);
export const Network: Component<P> = (p) => (
  <Svg size={p.size}><rect x="9" y="2" width="6" height="5" rx="1" /><rect x="2" y="17" width="6" height="5" rx="1" /><rect x="16" y="17" width="6" height="5" rx="1" /><path d="M12 7v5M12 12H5v5M12 12h7v5" /></Svg>
);
export const Box: Component<P> = (p) => (
  <Svg size={p.size}><path d="m3 8 9-5 9 5-9 5-9-5z" /><path d="M3 8v9l9 5 9-5V8" /><path d="M12 13v9" /></Svg>
);
// Boxes is several of Box: the mark for a system, a group of components
// (#3745). It stays out of iconByName so no type can take it.
export const Boxes: Component<P> = (p) => (
  <Svg size={p.size}><path d="m7 4 5-2.5L17 4l-5 2.5z" /><path d="M7 4v5.5l5 2.5 5-2.5V4" /><path d="M12 6.5V12" /><path d="m2 13.5 5-2.5 5 2.5L7 16z" /><path d="M2 13.5V19l5 2.5 5-2.5v-5.5" /><path d="M7 16v5.5" /><path d="m12 13.5 5-2.5 5 2.5-5 2.5z" /><path d="M12 13.5V19l5 2.5 5-2.5v-5.5" /><path d="M17 16v5.5" /></Svg>
);
export const AppWindow: Component<P> = (p) => (
  <Svg size={p.size}><rect x="2" y="4" width="20" height="16" rx="2" /><path d="M2 9h20" /><path d="M5.5 6.5h.01" /></Svg>
);

// resolveIcon maps an icon key (a location_type's or a component_type's) to
// its glyph component, falling back to MapPin for an unknown or missing key,
// so the API can add a new type icon without a coordinated console release
// (the tree stays renderable meanwhile).
export const iconByName: Record<string, Component<P>> = {
  landmark: Landmark,
  building: Building,
  layers: Layers,
  "door-open": DoorOpen,
  "map-pin": MapPin,
  monitor: Monitor,
  projector: Projector,
  tv: Tv,
  shuffle: Shuffle,
  video: Video,
  cpu: Cpu,
  speaker: Speaker,
  mic: Mic,
  camera: Camera,
  touchpad: Touchpad,
  network: Network,
  box: Box,
  "app-window": AppWindow,
  server: Server,
  // The OAVC taxonomy types (#802): each maps an existing glyph.
  grid: Grid,
  pencil: Pencil,
  sliders: Sliders,
  "grip-vertical": GripVertical,
  clock: Clock,
  eye: Eye,
};
export const resolveIcon = (name: string | undefined | null): Component<P> =>
  (name && iconByName[name]) || MapPin;
export const Users: Component<P> = (p) => (
  <Svg size={p.size}><circle cx="9" cy="8" r="3.5" /><path d="M2.5 20c0-3.6 2.9-6 6.5-6s6.5 2.4 6.5 6" /><path d="M16 4.6a3.5 3.5 0 0 1 0 6.8" /><path d="M18 14.3c2 .7 3.5 2.5 3.5 5.7" /></Svg>
);

export const Wrench: Component<P> = (p) => (
  <Svg size={p.size}><path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" /></Svg>
);

// The Telemetry list's kind icons (#3093): a metric is a measurement (lucide's
// Activity), a property a state it is in (lucide's ToggleLeft).
export const ActivityIcon: Component<P> = (p) => (
  <Svg size={p.size}><polyline points="22 12 18 12 15 21 9 3 6 12 2 12" /></Svg>
);
export const ToggleIcon: Component<P> = (p) => (
  <Svg size={p.size}><rect width="20" height="12" x="2" y="6" rx="6" ry="6" /><circle cx="8" cy="12" r="2" /></Svg>
);

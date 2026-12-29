// The console's stacking layers, one scale for the whole SPA. A layer is set as
// an inline z-index from here (Tailwind classes carry no CSS in unit tests, and
// a number written in each file drifts). Order, low to high: the page and its
// blades, a drawer opened over a blade, a tooltip, a toast, the sign-in box. A tooltip and a
// toast are portaled to the body, so they have to outrank every drawer or they
// draw behind it (#3858). A new layer goes here, not as a bigger number in a file.
export const LAYER = {
  // A drawer opened over the blade stack (blades stack up from 61).
  drawerOverBlade: 1000,
  // The question such a drawer asks before it closes (#3913).
  confirmOverDrawer: 1050,
  tooltip: 1100,
  toast: 1200,
  // The sign-in box covers everything: nothing under it may be used (#4194).
  signIn: 1300,
} as const;

export const layerStyle = (layer: keyof typeof LAYER) => ({ "z-index": LAYER[layer] });

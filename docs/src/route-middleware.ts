// Starlight route middleware (#3145): autogenerate labels a group by its raw
// directory name, so each one under the hand-written sections is relabelled in
// Title Case (src/lib/sidebar-groups.mjs). Reference keeps its own labels.
import { defineRouteMiddleware } from '@astrojs/starlight/route-data';
import type { StarlightRouteData } from '@astrojs/starlight/route-data';
import { groupLabel, isDirectoryLabel } from './lib/sidebar-groups.mjs';

type Entry = StarlightRouteData['sidebar'][number];

function relabel(entries: Entry[]) {
  for (const e of entries) {
    if (e.type !== 'group') continue;
    if (isDirectoryLabel(e.label)) e.label = groupLabel(e.label);
    relabel(e.entries);
  }
}

export const onRequest = defineRouteMiddleware((context) => {
  relabel(context.locals.starlightRoute.sidebar.filter((e) => e.label !== 'Reference'));
});

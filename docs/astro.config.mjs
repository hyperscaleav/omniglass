// @ts-check
import { unified } from '@astrojs/markdown-remark';
import mdx from '@astrojs/mdx';
import sitemap from '@astrojs/sitemap';
import starlight from '@astrojs/starlight';
import d2 from 'astro-d2';
import { defineConfig } from 'astro/config';
import { fileURLToPath } from 'node:url';
import remarkDirective from 'remark-directive';
import { LOG_PATH, OLD_LOG_PATH, parseDecisions, readDecisionDir } from './src/lib/decisions.mjs';
import starlightOpenAPI, { openAPISidebarGroups } from 'starlight-openapi';
import { remarkScreenshots } from './src/plugins/remark-screenshots.mjs';
import { remarkWalkthroughs } from './src/plugins/remark-walkthroughs.mjs';

// Every decision's page moved with the log (#3145); its old URL redirects to the new one.
const adrRedirects = Object.fromEntries(
  parseDecisions(readDecisionDir(fileURLToPath(new URL('./src/content/decisions', import.meta.url)))).map((d) => [
    `${OLD_LOG_PATH}${d.slug}/`,
    `${LOG_PATH}${d.slug}/`,
  ]),
);

export default defineConfig({
  site: 'https://docs.omniglass.hyperscaleav.com',
  // remark-directive parses `::screenshot{#id}` and `::walkthrough{#id}`;
  // remarkScreenshots and remarkWalkthroughs render the embeds from the page's
  // screenshots and walkthroughs sidecar recipes (the latter reading the recorder's
  // manifest under public/walkthroughs/).
  //
  // Astro 7 defaults to the Sätteri pipeline; these are remark plugins, so the
  // site keeps the unified (remark/rehype) processor, which .mdx inherits too.
  markdown: {
    processor: unified({
      remarkPlugins: [
        remarkDirective,
        remarkScreenshots,
        [remarkWalkthroughs, { publicDir: fileURLToPath(new URL('./public', import.meta.url)) }],
      ],
    }),
  },
  // Astro 7 changed the default to 'jsx' whitespace handling; keep v6's output.
  compressHTML: true,
  // Starlight 0.41 stopped forcing the ':where()' scoping strategy; keep it, so
  // component styles keep the specificity custom.css was written against.
  scopedStyleStrategy: 'where',
  // The monolithic "the console" guide was split into per-flow operator pages.
  // Keep its old URL alive for external links and bookmarks.
  redirects: {
    // The Developer section replaced the CLI, agent, lab and PR preview guides (#2159).
    '/guides/cli/': '/developer/integration/cli/',
    '/guides/agents/': '/developer/integration/agents/',
    '/guides/lab/': '/developer/contributing/lab/',
    '/guides/pr-previews/': '/developer/contributing/pr-previews/',
    '/guides/console/': '/user-guide/',
    // The Deployment guides became the Deployment section (#2160).
    '/guides/deployment/': '/deployment/',
    '/guides/install/': '/deployment/install/',
    '/guides/container-image/': '/deployment/container-image/',
    '/guides/helm/': '/deployment/helm/',
    '/architecture/datapoints/': '/concepts/telemetry/properties/',
    // The joint Types guide split into one page per catalog (#598); the old
    // URL lands on the location half, which inherited most of its content.
    '/guides/admin/types/': '/admin-guide/catalog/location-types/',
    // The Admin guide's access and values pages became the Admin section (#2158);
    // secret types folded into the secrets page.
    '/guides/admin/': '/admin-guide/',
    '/guides/admin/users/': '/admin-guide/access/users/',
    '/guides/admin/access/': '/admin-guide/access/roles/',
    '/guides/admin/audit/': '/admin-guide/access/audit/',
    '/guides/admin/secrets/': '/admin-guide/values/secrets/',
    '/guides/admin/secret-types/': '/admin-guide/values/secrets/#secret-types',
    '/guides/admin/variables/': '/admin-guide/values/variables/',
    '/guides/admin/files/': '/admin-guide/values/files/',
    // The Drivers page joined the Admin section and its spec reference the Developer section (#2200).
    '/guides/admin/drivers/': '/admin-guide/catalog/drivers/',
    // The catalog pages joined the Admin section (#2190); vendors folded into
    // the products page.
    '/guides/admin/location-types/': '/admin-guide/catalog/location-types/',
    '/guides/admin/tags/': '/admin-guide/values/tags/',
    '/guides/admin/products/': '/admin-guide/catalog/products/',
    '/guides/admin/vendors/': '/admin-guide/catalog/products/#vendors',
    '/guides/admin/properties/': '/admin-guide/catalog/properties/',
    '/guides/admin/metrics/': '/admin-guide/catalog/metrics/',
    '/guides/admin/events/': '/admin-guide/catalog/events/',
    '/guides/admin/commands/': '/admin-guide/catalog/commands/',
    '/guides/admin/standards/': '/admin-guide/catalog/standards/',
    // The automation pages joined the Admin section (#2191).
    '/guides/admin/rules/': '/admin-guide/automation/rules/',
    '/guides/admin/calc-rules/': '/admin-guide/automation/calc-rules/',
    '/guides/admin/notifications/': '/admin-guide/automation/notifications/',
    // Find things in your fleet folded into the outline guide (#861).
    '/guides/operator/inventory/': '/user-guide/basics/fleet/',
    // The operator guide became the Operator section (#2157); alarms and
    // commands moved off the entity page onto their own.
    '/guides/operator/': '/user-guide/',
    '/guides/operator/sign-in/': '/user-guide/basics/sign-in/',
    '/guides/operator/fleet/': '/user-guide/basics/fleet/',
    '/guides/operator/entities/': '/user-guide/fleet-setup/entities/',
    '/guides/operator/notifications/': '/user-guide/daily-work/notifications/',
    '/guides/operator/templates/': '/user-guide/fleet-setup/templates/',
    '/guides/operator/collection/': '/user-guide/collection/outposts/',
    '/guides/operator/platform-health/': '/user-guide/platform/platform-health/',
    '/guides/operator/simulation/': '/user-guide/platform/simulation/',
    // The process pages moved beside the skills that run them (#3120); walkthroughs
    // had already become one of a demo's two recorders (#1132).
    '/contributing/visualization-inventory/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/assess-ui/references/visualization-inventory.md',
    '/contributing/feature-loops/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/run-feature-loop/references/feature-loops.md',
    '/contributing/design-system/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/assess-ui/references/design-system.md',
    '/contributing/learning-tool/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/learning-tool.md',
    '/contributing/primitive-first/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/primitive-first.md',
    '/contributing/slice-workflow/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/ship-slice/references/slice-workflow.md',
    '/contributing/autopilot/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/autopilot/references/autopilot.md',
    '/contributing/api-first/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/api-first.md',
    '/contributing/synthetic-user/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/explore/references/synthetic-user.md',
    '/contributing/demos/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/ship-slice/references/demos.md',
    '/contributing/labels/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/labels.md',
    '/contributing/titles-and-flows/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/titles-and-flows.md',
    '/contributing/docs-with-everything/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/docs-with-everything.md',
    '/contributing/agents-in-ci/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/agents-in-ci.md',
    '/contributing/test-driven/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/test-driven.md',
    '/contributing/release-ci/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/release-ci.md',
    '/contributing/walkthroughs/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/ship-slice/references/demos.md',
    // The collecting process became the outpost (ADR-2031, #2059).
    '/architecture/nodes/': '/concepts/collection/outposts/',
    // The pages describe only what is built, so the status grid and the build
    // log left (#3115); the release notes carry what shipped.
    '/architecture/status/': '/developer/architecture/',
    '/architecture/build-log/': 'https://github.com/hyperscaleav/omniglass/releases',
    // The frozen architecture glossary left for the generated one (#2320).
    '/architecture/glossary/': '/reference/glossary/',
    // The nav reads fundamentals to advanced (#3145): Start here became Getting Started,
    // Operator and Admin the User and Admin Guides, the user-facing Architecture pages
    // Core Concepts, and the internals the Developer Guide's Architecture group. The
    // decision log's old index is a page that carries its fragment on
    // (src/pages/architecture/decisions/index.astro); every ADR page's old URL is in
    // adrRedirects, generated from the decision files.
    '/start/': '/getting-started/',
    '/start/what-omniglass-is/': '/getting-started/',
    '/start/the-model/': '/getting-started/the-model/',
    '/start/first-ten-minutes/': '/getting-started/first-ten-minutes/',
    '/start/walkthroughs/': '/getting-started/walkthroughs/',
    '/architecture/roadmap/': '/getting-started/roadmap/',
    '/architecture/core-entities/': '/concepts/fleet/core-entities/',
    '/architecture/templates/': '/concepts/fleet/templates/',
    '/architecture/groups/': '/concepts/fleet/groups/',
    '/architecture/health/': '/concepts/health-and-alarms/health/',
    '/architecture/alarms-actions/': '/concepts/health-and-alarms/alarms-actions/',
    '/architecture/properties/': '/concepts/telemetry/properties/',
    '/architecture/events/': '/concepts/telemetry/events/',
    '/architecture/commands/': '/concepts/telemetry/commands/',
    '/architecture/collection/': '/concepts/collection/',
    '/architecture/transports/': '/concepts/collection/transports/',
    '/architecture/outposts/': '/concepts/collection/outposts/',
    '/architecture/simulation/': '/concepts/collection/simulation/',
    '/architecture/cascade/': '/concepts/values/cascade/',
    '/architecture/tags/': '/concepts/values/tags/',
    '/architecture/variables/': '/concepts/values/variables/',
    '/architecture/files/': '/concepts/values/files/',
    '/architecture/settings/': '/concepts/values/settings/',
    '/architecture/expressions/': '/concepts/rules/expressions/',
    '/architecture/calculations/': '/concepts/rules/calculations/',
    '/architecture/identity-access/': '/concepts/access/identity-access/',
    '/architecture/audit/': '/concepts/access/audit/',
    '/operator/': '/user-guide/',
    '/operator/sign-in/': '/user-guide/basics/sign-in/',
    '/operator/find/': '/user-guide/basics/find/',
    '/operator/fleet/': '/user-guide/basics/fleet/',
    '/operator/alarms/': '/user-guide/daily-work/alarms/',
    '/operator/commands/': '/user-guide/daily-work/commands/',
    '/operator/notifications/': '/user-guide/daily-work/notifications/',
    '/operator/add-a-component/': '/user-guide/fleet-setup/add-a-component/',
    '/operator/entities/': '/user-guide/fleet-setup/entities/',
    '/operator/templates/': '/user-guide/fleet-setup/templates/',
    '/operator/collection/': '/user-guide/collection/outposts/',
    '/operator/platform-health/': '/user-guide/platform/platform-health/',
    '/operator/simulation/': '/user-guide/platform/simulation/',
    '/admin/': '/admin-guide/',
    '/admin/users/': '/admin-guide/access/users/',
    '/admin/access/': '/admin-guide/access/roles/',
    '/admin/audit/': '/admin-guide/access/audit/',
    '/admin/secrets/': '/admin-guide/values/secrets/',
    '/admin/variables/': '/admin-guide/values/variables/',
    '/admin/files/': '/admin-guide/values/files/',
    '/admin/tags/': '/admin-guide/values/tags/',
    '/admin/settings/': '/admin-guide/values/settings/',
    '/admin/catalog-links/': '/admin-guide/catalog/',
    '/admin/location-types/': '/admin-guide/catalog/location-types/',
    '/admin/products/': '/admin-guide/catalog/products/',
    '/admin/drivers/': '/admin-guide/catalog/drivers/',
    '/admin/standards/': '/admin-guide/catalog/standards/',
    '/admin/properties/': '/admin-guide/catalog/properties/',
    '/admin/metrics/': '/admin-guide/catalog/metrics/',
    '/admin/events/': '/admin-guide/catalog/events/',
    '/admin/commands/': '/admin-guide/catalog/commands/',
    '/admin/rules/': '/admin-guide/automation/rules/',
    '/admin/calc-rules/': '/admin-guide/automation/calc-rules/',
    '/admin/notifications/': '/admin-guide/automation/notifications/',
    '/developer/api/': '/developer/integration/api/',
    '/developer/cli/': '/developer/integration/cli/',
    '/developer/agents/': '/developer/integration/agents/',
    '/developer/driver-spec/': '/developer/integration/driver-spec/',
    '/developer/lab/': '/developer/contributing/lab/',
    '/developer/lab-running/': '/developer/contributing/lab/running/',
    '/developer/lab-scale/': '/developer/contributing/lab/scale/',
    '/developer/lab-measuring/': '/developer/contributing/lab/measuring/',
    '/developer/lab-manifest/': '/developer/contributing/lab/manifest/',
    '/developer/pr-previews/': '/developer/contributing/pr-previews/',
    '/architecture/': '/developer/architecture/',
    '/architecture/storage/': '/developer/architecture/storage/',
    '/architecture/data-model/': '/developer/architecture/data-model/',
    '/architecture/messaging/': '/developer/architecture/messaging/',
    '/architecture/workers/': '/developer/architecture/workers/',
    '/architecture/time/': '/developer/architecture/time/',
    '/architecture/self-monitoring/': '/developer/architecture/self-monitoring/',
    '/architecture/scaling/': '/developer/architecture/scaling/',
    '/architecture/api/': '/developer/architecture/api/',
    '/architecture/ui/': '/developer/architecture/ui/',
    '/architecture/views/': '/developer/architecture/views/',
    '/architecture/ai/': '/developer/architecture/ai/',
    ...adrRedirects,
  },
  integrations: [
    // Diagrams are authored in D2 and rendered to inline SVG. ELK layout; dark theme
    // 200, light theme 0; inline so the SVG embeds in the page and the brand tokens in
    // custom.css can theme it with the light/dark toggle.
    //
    // skipGeneration: the SVGs are pre-rendered with the d2 binary and committed under
    // public/d2/, and the build only inlines them. This keeps the Cloudflare Pages build
    // hermetic (no d2 binary, and the D2 WASM mis-parses our source). Regenerate after
    // editing any diagram: `pnpm diagrams` (d2 binary on PATH). See /docs-diagram.
    d2({
      layout: 'elk',
      pad: 24,
      inline: true,
      theme: { default: '0', dark: '200' },
      skipGeneration: true,
    }),
    starlight({
      title: 'Omniglass',
      description:
        'Open observability and control plane for AV and IT fleets, and a place to learn monitoring by operating the real thing.',
      logo: {
        light: './public/logo-light.svg',
        dark: './public/logo-dark.svg',
        alt: 'Omniglass',
        replacesTitle: true,
      },
      favicon: '/favicon.svg',
      plugins: [
        // Generate the API reference pages from the committed OpenAPI document
        // (itself generated by `make gen`), so the reference tracks the API and
        // never drifts. Rendered under /reference/api/.
        starlightOpenAPI([
          {
            base: 'reference/api',
            label: 'API reference',
            schema: '../api/openapi.yaml',
          },
        ]),
      ],
      // Relabels each autogenerated group from its directory name (#3145).
      routeMiddleware: './src/route-middleware.ts',
      components: {
        // Mount the diagram lightbox (click-to-expand) on every page.
        Head: './src/components/Head.astro',
      },
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/hyperscaleav/omniglass',
        },
      ],
      editLink: {
        baseUrl: 'https://github.com/hyperscaleav/omniglass/edit/main/docs/',
      },
      sidebar: [
        // Seven sections, read top to bottom from fundamentals to advanced (#3145). Each is a
        // directory and each group a subdirectory, so the sidebar is generated: a new page needs
        // no edit here and orders itself with sidebar.order. A group's label is its directory's
        // name in Title Case (src/route-middleware.ts). Only Getting Started loads open; Starlight
        // opens the section and group that hold the current page.
        { label: 'Getting Started', items: [{ autogenerate: { directory: 'getting-started' } }] },
        { label: 'Core Concepts', collapsed: true, items: [{ autogenerate: { directory: 'concepts', collapsed: true } }] },
        { label: 'User Guide', collapsed: true, items: [{ autogenerate: { directory: 'user-guide', collapsed: true } }] },
        { label: 'Admin Guide', collapsed: true, items: [{ autogenerate: { directory: 'admin-guide', collapsed: true } }] },
        { label: 'Deployment Guide', collapsed: true, items: [{ autogenerate: { directory: 'deployment', collapsed: true } }] },
        { label: 'Developer Guide', collapsed: true, items: [{ autogenerate: { directory: 'developer', collapsed: true } }] },
        // Listed, not autogenerated, the one section that is: the API pages are routes injected by
        // starlight-openapi, not files in reference/, and autogenerate would label the cli/ and mcp/
        // directories by their raw names. Every page here is written by a generator, so a new one
        // already means a generator change, and its entry lands in the same PR.
        {
          label: 'Reference',
          collapsed: true,
          items: [
            { label: 'Overview', slug: 'reference' },
            // All generated: the glossary by cmd/vocabgen, the CLI pages by cmd/docsgen, the MCP tools pages by
            // cmd/mcpgen (and its skills page from the embedded skills), the API groups by starlight-openapi. None is hand-maintained.
            { label: 'Glossary', slug: 'reference/glossary' },
            // CLI and MCP tools are one page per command group or resource, written by their generators, so
            // each is autogenerated: the label is the page's `sidebar.label` and the index sorts first.
            { label: 'CLI', collapsed: true, items: [{ autogenerate: { directory: 'reference/cli' } }] },
            {
              label: 'MCP tools',
              collapsed: true,
              items: [{ label: 'Overview', slug: 'reference/mcp' }, { autogenerate: { directory: 'reference/mcp/tools' } }],
            },
            { label: 'MCP skills', slug: 'reference/mcp/skills' },
            ...openAPISidebarGroups,
          ],
        },
      ],
      customCss: ['./src/styles/custom.css'],
      expressiveCode: {
        themes: ['github-light', 'github-dark'],
      },
    }),
    mdx(),
    // The decision log's old URL is a page only to carry a fragment on (#3145); it is not content.
    sitemap({ filter: (page) => page !== new URL(OLD_LOG_PATH, 'https://docs.omniglass.hyperscaleav.com').href }),
  ],
});

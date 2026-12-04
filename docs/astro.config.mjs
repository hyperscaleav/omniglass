// @ts-check
import { unified } from '@astrojs/markdown-remark';
import mdx from '@astrojs/mdx';
import sitemap from '@astrojs/sitemap';
import starlight from '@astrojs/starlight';
import d2 from 'astro-d2';
import { defineConfig } from 'astro/config';
import { fileURLToPath } from 'node:url';
import remarkDirective from 'remark-directive';
import starlightOpenAPI, { openAPISidebarGroups } from 'starlight-openapi';
import { remarkFragments } from './src/plugins/remark-fragments.mjs';
import { remarkScreenshots } from './src/plugins/remark-screenshots.mjs';
import { remarkWalkthroughs } from './src/plugins/remark-walkthroughs.mjs';

export default defineConfig({
  site: 'https://docs.omniglass.hyperscaleav.com',
  // remark-directive parses `::screenshot{#id}` and `::walkthrough{#id}`;
  // remarkScreenshots and remarkWalkthroughs render the embeds from the page's
  // screenshots and walkthroughs sidecar recipes (the latter reading the recorder's
  // manifest under public/walkthroughs/). remarkFragments splices the decision
  // log's entries (one file each under src/content/decisions/) into its page
  // before the parse (#1095).
  //
  // Astro 7 defaults to the Sätteri pipeline; these are remark plugins, so the
  // site keeps the unified (remark/rehype) processor, which .mdx inherits too.
  markdown: {
    processor: unified({
      remarkPlugins: [
        [remarkFragments, { contentDir: fileURLToPath(new URL('./src/content', import.meta.url)) }],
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
    '/guides/cli/': '/developer/cli/',
    '/guides/agents/': '/developer/agents/',
    '/guides/lab/': '/developer/lab/',
    '/guides/pr-previews/': '/developer/pr-previews/',
    '/guides/console/': '/operator/',
    // The Deployment guides became the Deployment section (#2160).
    '/guides/deployment/': '/deployment/',
    '/guides/install/': '/deployment/install/',
    '/guides/container-image/': '/deployment/container-image/',
    '/guides/helm/': '/deployment/helm/',
    '/architecture/datapoints/': '/architecture/properties/',
    // The joint Types guide split into one page per catalog (#598); the old
    // URL lands on the location half, which inherited most of its content.
    '/guides/admin/types/': '/admin/location-types/',
    // The Admin guide's access and values pages became the Admin section (#2158);
    // secret types folded into the secrets page.
    '/guides/admin/': '/admin/',
    '/guides/admin/users/': '/admin/users/',
    '/guides/admin/access/': '/admin/access/',
    '/guides/admin/audit/': '/admin/audit/',
    '/guides/admin/secrets/': '/admin/secrets/',
    '/guides/admin/secret-types/': '/admin/secrets/#secret-types',
    '/guides/admin/variables/': '/admin/variables/',
    '/guides/admin/files/': '/admin/files/',
    // The Drivers page joined the Admin section and its spec reference the Developer section (#2200).
    '/guides/admin/drivers/': '/admin/drivers/',
    // The catalog pages joined the Admin section (#2190); vendors folded into
    // the products page.
    '/guides/admin/location-types/': '/admin/location-types/',
    '/guides/admin/tags/': '/admin/tags/',
    '/guides/admin/products/': '/admin/products/',
    '/guides/admin/vendors/': '/admin/products/#vendors',
    '/guides/admin/properties/': '/admin/properties/',
    '/guides/admin/metrics/': '/admin/metrics/',
    '/guides/admin/events/': '/admin/events/',
    '/guides/admin/commands/': '/admin/commands/',
    '/guides/admin/standards/': '/admin/standards/',
    // The automation pages joined the Admin section (#2191).
    '/guides/admin/rules/': '/admin/rules/',
    '/guides/admin/calc-rules/': '/admin/calc-rules/',
    '/guides/admin/notifications/': '/admin/notifications/',
    // Find things in your fleet folded into the outline guide (#861).
    '/guides/operator/inventory/': '/operator/fleet/',
    // The operator guide became the Operator section (#2157); alarms and
    // commands moved off the entity page onto their own.
    '/guides/operator/': '/operator/',
    '/guides/operator/sign-in/': '/operator/sign-in/',
    '/guides/operator/fleet/': '/operator/fleet/',
    '/guides/operator/entities/': '/operator/entities/',
    '/guides/operator/notifications/': '/operator/notifications/',
    '/guides/operator/templates/': '/operator/templates/',
    '/guides/operator/collection/': '/operator/collection/',
    '/guides/operator/platform-health/': '/operator/platform-health/',
    '/guides/operator/simulation/': '/operator/simulation/',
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
    '/contributing/docs-with-everything/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/docs-with-everything.md',
    '/contributing/agents-in-ci/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/agents-in-ci.md',
    '/contributing/test-driven/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/test-driven.md',
    '/contributing/release-ci/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/release-ci.md',
    '/contributing/walkthroughs/': 'https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/ship-slice/references/demos.md',
    // The collecting process became the outpost (ADR-2031, #2059).
    '/architecture/nodes/': '/architecture/outposts/',
    // The pages describe only what is built, so the status grid and the build
    // log left (#3115); the release notes carry what shipped.
    '/architecture/status/': '/architecture/',
    '/architecture/build-log/': 'https://github.com/hyperscaleav/omniglass/releases',
    // The frozen architecture glossary left for the generated one (#2320).
    '/architecture/glossary/': '/reference/glossary/',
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
        // The rebuilt site, by audience (#2153). Each section's sidebar is generated from its
        // directory, so a new page needs no edit here; a page orders itself with sidebar.order.
        { label: 'Start here', items: [{ autogenerate: { directory: 'start' } }] },
        { label: 'Operator', items: [{ autogenerate: { directory: 'operator' } }] },
        { label: 'Admin', items: [{ autogenerate: { directory: 'admin' } }] },
        { label: 'Developer', items: [{ autogenerate: { directory: 'developer' } }] },
        { label: 'Deployment', items: [{ autogenerate: { directory: 'deployment' } }] },
        { label: 'Architecture', items: [{ autogenerate: { directory: 'architecture' } }] },
        // Listed, not autogenerated, the one section that is: the API pages are routes injected by
        // starlight-openapi, not files in reference/, and autogenerate would label the cli/ and mcp/
        // directories by their raw names. Every page here is written by a generator, so a new one
        // already means a generator change, and its entry lands in the same PR.
        {
          label: 'Reference',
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
    sitemap(),
  ],
});

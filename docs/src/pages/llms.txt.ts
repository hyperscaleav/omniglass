import type { APIRoute } from 'astro';
import { pages, SECTION_ORDER } from '../lib/docs';
import { LOG_PATH } from '../lib/decisions.mjs';

export const prerender = true;

export const GET: APIRoute = () => {
  const list = (section: string) =>
    pages
      .filter((p) => p.section === section)
      .map((p) => `- [${p.title}](${p.url})${p.description ? `: ${p.description}` : ''}`)
      .join('\n');

  const out = [
    '# Omniglass',
    '',
    '> Open, AV-native observability and control plane for AV and IT fleets: one Go binary over PostgreSQL. The docs describe what is built today.',
    '',
    `The full documentation as one file: [/llms-full.txt](/llms-full.txt). The decision log, one page per architecture decision: [${LOG_PATH}](${LOG_PATH}).`,
  ];

  for (const section of SECTION_ORDER) {
    const items = list(section);
    if (items) out.push('', `## ${section}`, '', items);
  }
  out.push('');

  return new Response(out.join('\n'), {
    headers: { 'Content-Type': 'text/plain; charset=utf-8' },
  });
};

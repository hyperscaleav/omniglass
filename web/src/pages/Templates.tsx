import { Show, createContext, createMemo, createSignal, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useNavigate } from "../lib/base";
import { useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import KVStacked from "../components/KVStacked";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import TemplatePreview from "../components/TemplatePreview";
import StartFromTemplateForm from "../components/StartFromTemplateForm";
import { identityColumn } from "../components/IdentityCell";
import { Plus } from "../components/icons";
import { useMe } from "../lib/auth";
import { entityLabel } from "../lib/entities";
import { type Chip } from "../lib/predicate";
import { type BladeDef, createBladeController, useBladeEdit } from "../lib/blades";
import { whenGone } from "../lib/leave_guard";
import {
  type Template,
  templatesQuery,
  TEMPLATE_HINT,
  permText,
  startMissing,
  templateSummary,
} from "../lib/templates";

// Templates (Catalog, #1329): the catalog of example standards the binary
// ships, the one template kind (ADR-3287). A row opens a blade that renders
// what the template creates from its own body, and "Start from this template"
// (gated by standard:create) opens the standard form in a Drawer. A template is
// read-only and is never a row: what starts from one is the operator's own, and
// nothing points back (ADR-0071), which is what the rail's (i) teaches.

export { TEMPLATE_HINT };

// The Creates cell names a variant's parent by its label, read from the whole catalog.
const columnsOf = (all: () => Template[]): FlatColumn<Template>[] => [
  identityColumn<Template>(),
  { key: "creates", label: "Creates", width: "300px", cell: (t) => <span class="text-sm text-base-content/70">{templateSummary(t, all())}</span> },
];

type TemplatesUi = { openStart: (name: string) => void };
const TemplatesUiContext = createContext<TemplatesUi | null>(null);

export default function Templates(): JSX.Element {
  const navigate = useNavigate();
  const templates = useRead(templatesQuery);
  const rows = createMemo(() => templates.data ?? []);
  const blades = createBladeController();

  const [chips, setChips] = createSignal<Chip[]>([]);

  const [starting, setStarting] = createSignal<string | null>(null);
  const startRow = () => rows().find((t) => t.name === starting());

  return (
    <TemplatesUiContext value={{ openStart: (name) => { blades.close(); setStarting(name); } }}>
      <FlatList<Template>
        config={{
          entity: { name: "template", plural: "templates" },
          rows,
          loading: () => templates.isPending,
          error: () => templates.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (t) => `${entityLabel(t)} ${t.name}`, values: () => [] },
          ],
          filterPlaceholder: "filter templates by name…",
          columns: columnsOf(rows),
          empty: "No templates in this catalog.",
          rowId: (t) => t.name,
          blades: { registry: { template: templateBlade }, rootKind: "template", controller: blades },
          chips,
          onChips: setChips,
          railExtra: () => (
            <span class="mr-1 inline-flex items-center gap-1.5 text-[12px] text-muted" data-testid="template-teach">
              An example you clone, then own
              <InfoTip label="templates" text={TEMPLATE_HINT} />
            </span>
          ),
        }}
      />
      <Show when={starting() ? startRow() : undefined}>
        {(t) => {
          // Closed while unanswered: the late answer moves nothing (#4180).
          const gone = whenGone();
          return (
            <Drawer open={true} onClose={() => setStarting(null)} title={<span>Start from {entityLabel(t())}</span>}>
              <StartFromTemplateForm template={t()} all={rows()} onDone={(href) => { if (gone()) return; setStarting(null); navigate(href); }} />
            </Drawer>
          );
        }}
      </Show>
    </TemplatesUiContext>
  );
}

function useTemplateRow(name: string): () => Template | undefined {
  const templates = useRead(templatesQuery);
  return () => (templates.data ?? []).find((t) => t.name === name);
}

function TemplateBladeTitle(p: { name: string }): JSX.Element {
  const row = useTemplateRow(p.name);
  return <BladeTitle row={row} fallback={p.name} />;
}

export const templateBlade: BladeDef = {
  Title: (p) => <TemplateBladeTitle name={p.id} />,
  Body: (p) => <TemplateBladeBody name={p.id} />,
};

function TemplateBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const ui = useContext(TemplatesUiContext) ?? undefined;
  const templates = useRead(templatesQuery);
  const row = () => (templates.data ?? []).find((t) => t.name === p.name);
  // The parent named as the Creates column names it: its template's label.
  const parentLabel = (name: string) => {
    const t = (templates.data ?? []).find((x) => x.name === name);
    return t ? entityLabel(t) : name;
  };
  // What the route asks of a start: standard:create.
  const missing = createMemo(() => {
    const t = row();
    return t ? startMissing(t, me.data) : [];
  });
  const mayStart = () => !!row() && missing().length === 0;

  useBladeEdit().bind({
    primary: () => (row() && mayStart() && ui ? { label: "Start from this template", icon: <Plus size={15} />, onClick: () => ui.openStart(p.name) } : undefined),
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Template not found.</p>}>
      {(t) => (
        <div class="flex flex-col gap-4">
          <Show when={t().description}>
            <p class="text-sm text-base-content/70">{t().description}</p>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<span class="font-data">{t().name}</span>} />
            <Show when={t().standard?.parent}>
              <KVStacked label="Variant of" hint="A variant is created only once you hold the standard it hangs off." value={parentLabel(t().standard!.parent!)} />
            </Show>
            <Show when={!mayStart()}>
              <KVStacked label="To start one" hint="Starting one writes every piece as you, so it needs each permission those writes need." value={<span data-testid="start-needs" class="font-data text-xs text-muted">needs {permText(missing())}</span>} />
            </Show>
          </div>
          <Eyebrow label="Contents" hint="Read from the template itself." />
          <TemplatePreview template={t()} />
        </div>
      )}
    </Show>
  );
}

import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useSearchParams } from "@solidjs/router";
import { useQuery } from "@tanstack/solid-query";
import Button from "./Button";
import { X } from "./icons";
import { FROM_PARAM, TEMPLATES_KEY, listTemplates } from "../lib/templates";
import { entityLabel } from "../lib/entities";
import { parseRange } from "../lib/time_range";

// TemplateNotice (#1329): the one line the Standards page says after a standard
// created from a template lands the operator on it (the standard template is the
// one kind, ADR-3287). The page was reached with `?from=<template>`; the notice
// names the template. Dismissing it drops the param, so a reload or a shared
// link does not repeat it.
export default function TemplateNotice(): JSX.Element {
  const [params, setParams] = useSearchParams();
  const from = () => {
    // An absolute time range (#2304) spells its start ?from= too: that is a
    // window, not a template.
    if (parseRange(params as Record<string, string | string[] | undefined>).kind === "absolute") return "";
    const v = params[FROM_PARAM];
    return (Array.isArray(v) ? v[0] : v) || "";
  };
  const templates = useQuery(() => ({ queryKey: TEMPLATES_KEY, queryFn: listTemplates, enabled: !!from() }));
  const label = () => {
    const t = (templates.data ?? []).find((x) => x.name === from());
    return t ? entityLabel(t) : from();
  };
  return (
    <Show when={from()}>
      <div role="status" data-testid="template-notice" class="alert alert-info alert-soft flex items-start gap-3 text-sm">
        <span class="flex-1">
          Started from template <strong>{label()}</strong>.
        </span>
        <Button size="xs" square icon={X} label="Dismiss" onClick={() => setParams({ [FROM_PARAM]: undefined }, { replace: true })} />
      </div>
    </Show>
  );
}

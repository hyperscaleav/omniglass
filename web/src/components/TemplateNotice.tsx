import { Show, type JSX } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { useQuery } from "@tanstack/solid-query";
import Button from "./Button";
import { X } from "./icons";
import { FROM_PARAM, TEMPLATES_KEY, listTemplates } from "../lib/templates";
import { entityLabel } from "../lib/entities";
import { parseRange } from "../lib/time_range";

// TemplateNotice (#1329): the one line a created row's page says after a create
// from a template lands the operator on it. The page was reached with
// `?from=<template>`; the notice names the template, then plainly what is left
// (components to attach) and what else was created (standards). Dismissing it drops
// the param, so a reload or a shared link does not repeat it.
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
  const one = (k: string) => {
    const v = params[k];
    return (Array.isArray(v) ? v[0] : v) || "";
  };
  const created = () => one("created_standards").split(",").filter(Boolean);
  const unattached = () => Number(one("unattached")) || 0;
  const label = () => {
    const t = (templates.data ?? []).find((x) => x.name === from());
    return t ? entityLabel(t) : from();
  };
  return (
    <Show when={from()}>
      <div role="status" data-testid="template-notice" class="alert alert-info alert-soft flex items-start gap-3 text-sm">
        <span class="flex-1">
          Started from template <strong>{label()}</strong>.
          <Show when={unattached() > 0}>
            {" "}{unattached()} {unattached() === 1 ? "component needs" : "components need"} attaching.
          </Show>
          <Show when={created().length > 0}>
            {" "}Also created the standard{created().length > 1 ? "s" : ""} <strong>{created().join(", ")}</strong>.
          </Show>
        </span>
        <Button size="xs" square icon={X} label="Dismiss" onClick={() => setParams({ [FROM_PARAM]: undefined, created_standards: undefined, unattached: undefined }, { replace: true })} />
      </div>
    </Show>
  );
}

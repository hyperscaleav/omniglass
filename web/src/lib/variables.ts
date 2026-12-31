import { api } from "../api/client";

// The variables data layer: thin typed wrappers over the generated client. A
// variable is a typed, plaintext free value (a macro) owned on the exclusive arc
// (platform, or one of the location / system / component trees) and resolved down
// the cascade. Unlike a secret, the value is shown in the clear.

import { isIsoDate, isLifecycleDate } from "./lifecycle";
import { query } from "@solidjs/router";
import { TOO_LARGE, isWhole, jsonTooLarge, tooLarge } from "./whole_number";

export type ValueType = "string" | "int" | "float" | "bool" | "json";

export const VALUE_TYPES: ValueType[] = ["string", "int", "float", "bool", "json"];

export type Variable = {
  id: string;
  name: string;
  // The friendly string an operator reads. Optional: a variable with none
  // renders its name verbatim, through entityLabel like every other row.
  label?: string;
  value_type: string;
  owner_kind: string;

  owner_name?: string;
  value: unknown;
};

export const variablesQuery = query(listVariables, "variables");

export type OwnerKind = "platform" | "location" | "system" | "component";

export type CreateVariable = {
  name: string;
  label?: string;
  value_type: ValueType;
  owner_kind: OwnerKind;
  owner?: string;
  value: unknown;
};

export async function listVariables(): Promise<Variable[]> {
  const { data, error } = await api.GET("/variables");
  if (error) throw error;
  return (data?.variables ?? []) as Variable[];
}

export async function createVariable(body: CreateVariable): Promise<Variable> {
  const { data, error } = await api.POST("/variables", { body });
  if (error) throw error;
  return data as Variable;
}

// updateVariable replaces the value (validated against the fixed value_type) and
// patches the label; name, type, and owner are fixed at creation. Both fields
// are optional and independent: omitting the value leaves it alone, omitting the
// label leaves it, and an empty label clears it.
export type UpdateVariable = {
  value?: unknown;
  label?: string;
};

export async function updateVariable(id: string, body: UpdateVariable): Promise<Variable> {
  const { data, error } = await api.PATCH("/variables/{variable}", { params: { path: { variable: id } }, body });
  if (error) throw error;
  return data as Variable;
}

export async function deleteVariable(id: string): Promise<void> {
  const { error } = await api.DELETE("/variables/{variable}", { params: { path: { variable: id } } });
  if (error) throw error;
}

// displayValue renders a variable's polymorphic value as a compact string for a
// table cell or an input seed: a string as-is, a scalar via String(), an
// object/array as compact JSON.
export function displayValue(value: unknown): string {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}

// valueError says in plain words what to type when a new value will not parse
// as its value_type, or null when it will. The create form asks before it sends,
// so a bad value is named on its field and never posted (#3903).
export function valueError(valueType: ValueType, text: string): string | null {
  const n = Number(text);
  const number = text.trim() !== "" && Number.isFinite(n);
  if (valueType === "int") {
    if (tooLarge(text)) return TOO_LARGE;
    return number && isWhole(text) ? null : "Type a whole number, like 30.";
  }
  if (valueType === "float") return number ? null : "Type a number, like 1.5.";
  if (valueType !== "json") return null;
  try {
    JSON.parse(text);
    return jsonTooLarge(text) ? TOO_LARGE : null;
  } catch {
    return 'That is not valid JSON. Type something like {"key": "value"}, [1, 2], 5 or "text".';
  }
}

// parseInput turns a text input back into the typed value the API expects for a
// value_type: an int/float to a number, a bool to true/false, json parsed, a
// string left as text. A number or json that will not parse, or that the browser
// cannot hold exactly, throws with valueError's words as its detail, so the
// caller shows them instead of sending a different value.
export function parseInput(valueType: ValueType, text: string, typeName?: string): unknown {
  // A lifecycle date (#2366) is a string the catalog holds to an ISO-8601 date.
  if (typeName && isLifecycleDate(typeName) && !isIsoDate(text.trim())) {
    const bad = `"${text.trim()}" is not a date (YYYY-MM-DD).`;
    throw Object.assign(new Error(bad), { detail: bad });
  }
  if (valueType === "int" || valueType === "json") {
    const bad = valueError(valueType, text);
    if (bad) throw Object.assign(new Error(bad), { detail: bad });
  }
  switch (valueType) {
    case "int":
    case "float": {
      const n = Number(text);
      if (text.trim() === "" || Number.isNaN(n)) throw new Error(`not a ${valueType}: ${text}`);
      return n;
    }
    case "bool":
      return text === "true";
    case "json":
      return JSON.parse(text);
    default:
      return text;
  }
}

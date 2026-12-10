import { api } from "../api/client";
import { query } from "@solidjs/router";

// The secret_type catalog data layer: a typed wrapper over /secret-types.
// Read-only by design: the catalog is authoritative seed-owned reference data
// (the boot seed upserts it with ON CONFLICT DO UPDATE), so there are no write
// routes and no write wrappers. It stands apart from lib/location_types.ts so a
// caller without secret:read (a sensitive resource off the *:read viewer floor)
// never has this fetch on its path to the location catalog (#598). The Secrets
// page's type picker reads the same key, so the two never fetch twice.

export type SecretTypeField = {
  name: string;
  type: string;
  secret: boolean;
  origin: string;
};

export type SecretType = {
  // The namespace the row lives in (ADR-0318): builtin shipped, local the operator's.
  namespace: string;
  id: string;
  // The name, the operator-facing address (ADR-0062): pickers post and
  // look up by name, never the uuid.
  name: string;
  label: string;
  official: boolean;
  fields: SecretTypeField[];
};

export const secretTypesQuery = query(listSecretTypes, "secret_types");

export async function listSecretTypes(): Promise<SecretType[]> {
  const { data, error } = await api.GET("/secret-types");
  if (error) throw error;
  return (data?.secret_types ?? []).map((t) => ({
    namespace: t.namespace,
    id: t.id,
    name: t.name,
    label: t.label,
    official: t.official,
    fields: (t.fields ?? []) as SecretTypeField[],
  }));
}

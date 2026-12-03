// A rename form's name check (#3008). The form asks the rename itself, with
// validate_only, rather than the :checkName advisory: the dry run runs every
// check the rename runs, in the rename's own permission and scopes, and writes
// nothing. :checkName names a placement, and a grant on the renamed row alone
// may not read it (a system grant reads no location, a component grant on a
// child none of its ancestors), so it serves only a create form.

export type NameCheck = { valid: boolean; available: boolean; reason?: string };

const SLUG = /^[a-z0-9][a-z0-9-]*$/;
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// nameCheckOf reads a dry-run rename's answer as the check the form shows: a
// served dry run is an available name, a 409 a taken one, a 422 a name that is
// not valid (said in the words the form has always used). Any other refusal is
// not an answer about the name, so it is thrown for the form to report.
export function nameCheckOf(error: unknown, to: string): NameCheck {
  if (!error) return { valid: true, available: true };
  const problem = error as { status?: number; detail?: string };
  // A 409 is usually the name taken in its placement, and the server says where;
  // it is also a row whose name is not the operator's to move (a platform row),
  // so the server's own reason is what the form shows.
  if (problem.status === 409) return { valid: true, available: false, reason: problem.detail ?? "That name is already taken." };
  if (problem.status === 422) {
    if (UUID.test(to)) return { valid: false, available: false, reason: "A name cannot be a uuid: that form is reserved for an entity's id." };
    if (!SLUG.test(to)) return { valid: false, available: false, reason: "Use lowercase letters, digits, and hyphens." };
    return { valid: false, available: false, reason: problem.detail };
  }
  throw new Error(problem.detail ?? "the check was refused");
}

package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Secret-layer sentinel errors. The API maps them to status: the non-disclosing
// 404, the readable-but-not-actionable 403, the request faults (422), and the
// misconfiguration 500 when the server has no key provider.
var (
	ErrSecretNotFound      = errors.New("storage: secret not found")
	ErrSecretForbidden     = errors.New("storage: action not permitted on this secret")
	ErrSecretExists        = errors.New("storage: secret name already exists at this scope")
	ErrUnknownSecretType   = errors.New("storage: unknown secret_type")
	ErrSecretOwnerNotFound = errors.New("storage: secret owner not found")
	ErrSecretFieldInvalid  = errors.New("storage: secret field invalid for its type")
	ErrNoSecretProvider    = errors.New("storage: no encryption key provider configured")
	// ErrSecretInUse is a delete of a secret a notification target signs
	// with (#618): refused rather than leaving the send unsigned.
	ErrSecretInUse = errors.New("storage: a notification target binds this secret")
)

// SecretType is a catalog row: the named, per-field-typed shape a secret takes
// (snmp-community, basic-auth, ...). Fields carry the per-field secrecy and
// origin that drive encryption, masking, and the create gate. official marks the
// ship-with set, mirroring the other type catalogs.
type SecretType struct {
	// ID is the uuid primary key, Name the renameable slug handle (ADR-0062).
	ID string
	// Namespace is who named the type (#318): builtin for the platform's.
	Namespace             string
	Name                  string
	Official              bool
	Label                 string
	DefaultAdminSensitive bool // seeds the create form's admin_sensitive default
	Fields                []secret.Field
}

// Shape adapts the catalog row to the pure secret.Shape the primitive validates
// and masks against, so the crypto core never imports storage.
func (st SecretType) Shape() secret.Shape {
	return secret.Shape{Name: st.Name, Official: st.Official, Fields: st.Fields}
}

// Secret is one cascaded, encrypted value: its name (the cascade key), its type,
// its owner on the exclusive arc, and its per-field value map. A secret field's
// entry holds the {ct, nonce, wdek, kid} envelope; a non-secret field's entry
// holds its plaintext scalar. The plaintext of a secret field never leaves the
// envelope in this struct.
type Secret struct {
	ID           string
	Name         string
	Label        string // the friendly string an operator reads; empty falls back to Name
	SecretType   string
	SecretTypeID string
	OwnerKind    string  // platform | component | location (the system band is retired, ADR-0052)
	OwnerID      *string // the owning entity id; nil for the platform singleton
	OwnerName    string  // the owning entity's name (empty for platform), for display
	Fields       []ResolvedField
	// AdminSensitive flips this secret's actions to the :admin tier: it is hidden
	// from the directory and un-revealable for a caller without the admin tier,
	// regardless of placement. A platform credential is admin-sensitive; a routine
	// device secret is not.
	AdminSensitive bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
	// Source is where the secret comes from: SecretSourceStored (empty reads
	// the same) for a sealed row, SecretSourceEnv for one the server's
	// environment declares (#2223), which carries no fields and SourceVar,
	// the variable that declares it.
	Source    string
	SourceVar string
	// version is the digest of the sealed value (secretVersion), set on the
	// rows the audit writers read; unexported, so no projection can leak it.
	version string
}

// SecretSpec is the create input. OwnerName is the owning entity's name
// (resolved to its id), nil for a platform secret. Fields is the operator's
// plaintext field map, validated and sealed against the type's shape.
type SecretSpec struct {
	Name           string
	Label          string
	SecretType     string
	OwnerKind      string
	OwnerName      *string
	AdminSensitive *bool // nil defaults to the secret_type's default; creating a sensitive one requires the admin tier
	Fields         map[string]string
	// OwnerRead is the caller's read scope on the owner's tier
	// (<owner_kind>:read). It grants nothing: it only picks the refusal for an
	// owner outside the create scope, so one the caller cannot read answers as
	// one that does not exist (#3040).
	OwnerRead scope.Set
}

// SecretPatch is the update input. Fields merges over the stored value (an
// omitted field keeps its value), and Label is the separate instruction beside
// it: nil leaves the column alone, an empty string clears it. They are separate
// because a relabel must not re-seal a field and a field write must not wipe a
// label; the name, the type and the owner stay fixed at creation, which matters
// more here than elsewhere because the sealed fields are bound to
// (owner, name, field) as AAD.
type SecretPatch struct {
	Fields map[string]string
	Label  *string
}

// ResolvedField is one field as displayed: its name, its display value (the
// plaintext for a non-secret field, the fixed mask for a secret one), and
// whether it is secret. The real value of a secret field materializes only on
// the audited reveal path, never here.
type ResolvedField struct {
	Name   string
	Value  string
	Secret bool
}

// ResolvedSecret is one entry in a component's effective-secrets cascade: the
// winning-or-shadowed secret, the owner it comes from, and where that owner sits
// in the chain. Band orders the tiers (0 platform, 1 location, 2 system, 3
// component) and Depth is the distance up that tier's tree (0 at the nearest
// outpost); the highest band then lowest depth wins. Winner marks the resolved
// value; the shadowed entries are returned too so the surface can teach the
// override.
type ResolvedSecret struct {
	ID           string
	Name         string
	Label        string
	SecretType   string
	SecretTypeID string
	OwnerKind    string
	OwnerID      *string
	OwnerName    string
	Band         int
	Depth        int
	Winner       bool
	Fields       []ResolvedField
}

// --- secret_type catalog ----------------------------------------------------

func (p *PG) UpsertSecretType(ctx context.Context, st SecretType) error {
	schema, err := json.Marshal(st.Fields)
	if err != nil {
		return fmt.Errorf("storage: marshal secret_type %q schema: %w", st.ID, err)
	}
	if _, err := p.pool.Exec(ctx, `
		insert into secret_type (namespace, name, official, label, schema, default_admin_sensitive)
		values (case when $2 then 'builtin' else 'local' end, $1, $2, $3, $4, $5)
		on conflict (namespace, name) do update
			set official = excluded.official, label = excluded.label,
			    schema = excluded.schema, default_admin_sensitive = excluded.default_admin_sensitive`,
		st.Name, st.Official, labelOrNull(st.Label), schema, st.DefaultAdminSensitive); err != nil {
		return fmt.Errorf("storage: upsert secret_type %q: %w", st.Name, err)
	}
	return nil
}

func (p *PG) ListSecretTypes(ctx context.Context) ([]SecretType, error) {
	rows, err := p.pool.Query(ctx, `select id, name, official, coalesce(label, ''), default_admin_sensitive, schema, namespace from secret_type order by name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list secret_types: %w", err)
	}
	defer rows.Close()
	var out []SecretType
	for rows.Next() {
		st, err := scanSecretType(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *st)
	}
	return out, rows.Err()
}

func (p *PG) GetSecretType(ctx context.Context, id string) (*SecretType, error) {
	st, err := scanSecretType(p.pool.QueryRow(ctx,
		`select id, name, official, coalesce(label, ''), default_admin_sensitive, schema, namespace from `+refRows("secret_type", id)+` secret_type where `+catalogRefCol(id)+` = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrUnknownSecretType
	}
	return st, err
}

func scanSecretType(row pgx.Row) (*SecretType, error) {
	var st SecretType
	var schema []byte
	if err := row.Scan(&st.ID, &st.Name, &st.Official, &st.Label, &st.DefaultAdminSensitive, &schema, &st.Namespace); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(schema, &st.Fields); err != nil {
		return nil, fmt.Errorf("storage: unmarshal secret_type %q schema: %w", st.ID, err)
	}
	return &st, nil
}

// --- secret CRUD -------------------------------------------------------------

const secretCols = `id, name, coalesce(label, ''), (select st.name from secret_type st where st.id = secret.secret_type) as secret_type, secret.secret_type as secret_type_id, owner_kind, component_id, system_id, location_id, value, created_at, updated_at, admin_sensitive`

// CreateSecret seals a new secret at its owner scope. The owner is resolved and
// scope-checked (a platform secret needs an all create scope; a scoped one needs
// its owner within the create scope), the fields are validated and sealed
// against the type shape, and the row plus its audit are written in one
// transaction. Secret fields are AES-256-GCM sealed with their (owner, name,
// field) bound as AAD, so a ciphertext cannot be lifted into another row.
func (p *PG) CreateSecret(ctx context.Context, actorID string, spec SecretSpec, create scope.Set, canAdmin bool) (*Secret, error) {
	// The name is checked before the provider, so an illegal name is a 422 about the
	// name rather than a 500 about crypto configuration.
	if err := ValidateName("secret", spec.Name); err != nil {
		return nil, err
	}
	if p.secret == nil {
		return nil, ErrNoSecretProvider
	}
	// The environment holds this platform name: a stored one beside it would
	// make every bare-name reference ambiguous (#2223).
	if e := p.envSecretNamed(spec.Name); e != nil && spec.OwnerKind == "platform" {
		return nil, &SecretFromEnvError{Name: e.Name, Var: e.Var}
	}
	st, err := p.GetSecretType(ctx, spec.SecretType)
	if err != nil {
		return nil, err // ErrUnknownSecretType -> 422
	}
	// admin-sensitivity defaults to the type's default when the caller does not set
	// it. An admin-sensitive secret is an admin credential: only a caller who holds
	// the admin tier may create one, so an operator cannot mint a platform credential
	// (nor pick a type that defaults to admin-sensitive).
	adminSensitive := st.DefaultAdminSensitive
	if spec.AdminSensitive != nil {
		adminSensitive = *spec.AdminSensitive
	}
	if adminSensitive && !canAdmin {
		return nil, ErrSecretForbidden
	}
	shape := st.Shape()
	if len(shape.Fields) > 0 && len(shape.OperatorFields()) == 0 {
		// Every field is the platform's to fill (a webhook endpoint's token,
		// #1024): such a secret is minted by what owns it, never created.
		return nil, fmt.Errorf("%w: a %s secret is minted by the platform (a webhook endpoint mints its own token), not created", ErrSecretFieldInvalid, spec.SecretType)
	}
	if err := shape.ValidateInput(spec.Fields); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSecretFieldInvalid, err)
	}
	for _, f := range shape.OperatorFields() {
		if _, ok := spec.Fields[f.Name]; !ok {
			return nil, fmt.Errorf("%w: missing field %q", ErrSecretFieldInvalid, f.Name)
		}
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create secret: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ownerID, err := p.resolveSecretOwner(ctx, tx, spec.OwnerKind, spec.OwnerName, create, spec.OwnerRead)
	if err != nil {
		return nil, err
	}

	value, err := p.sealFields(ctx, shape, spec.OwnerKind, ownerID, spec.Name, spec.Fields)
	if err != nil {
		return nil, err
	}
	valueJSON, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("storage: marshal secret value: %w", err)
	}

	compID, sysID, locID := arcColumns(spec.OwnerKind, ownerID)
	s, err := scanSecretRow(tx.QueryRow(ctx, `
		insert into secret (name, label, secret_type, owner_kind, component_id, system_id, location_id, value, admin_sensitive)
		values ($1, $2, (select id from `+refRows("secret_type", spec.SecretType)+` secret_type where `+catalogRefCol(spec.SecretType)+` = $3), $4, $5, $6, $7, $8, $9)
		returning `+secretCols,
		spec.Name, labelOrNull(spec.Label), spec.SecretType, spec.OwnerKind, compID, sysID, locID,
		valueJSON, adminSensitive), shape)
	if err != nil {
		return nil, mapSecretWriteErr(err)
	}
	// A new secret can win an endpoint's input from the one it resolved before.
	if err := announceOutpostsOf(ctx, tx, secretUserOutpostsSQL, s.ID); err != nil {
		return nil, err
	}
	// The audit records the metadata only; the sealed value is never logged.
	if err := writeAuditRes(ctx, tx, actorID, "create", "secret", s.ID, nil, auditSecret(s)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create secret: %w", err)
	}
	s.OwnerName = ownerNameOf(spec.OwnerName)
	return s, nil
}

// ListSecrets returns the secrets the caller may see, with masked fields (the
// directory). Two filters compose: placement scope (a secret whose owner is not
// within the read scope is dropped, so a location-scoped operator sees only its
// subtree) and admin-sensitivity (an admin-sensitive secret is dropped unless the
// caller holds the admin tier). The masked value never leaks, so filtering after
// the scan is safe. The rows are loaded first, then filtered per owner, since the
// scope check runs its own query.
func (p *PG) ListSecrets(ctx context.Context, read scope.Set, canAdmin bool) ([]Secret, error) {
	shapes, err := p.shapeIndex(ctx)
	if err != nil {
		return nil, err
	}
	// Scope is injected into the query (the doctrine invariant): the all scope
	// takes every row, a rooted scope takes the arc predicate over the three
	// per-tier descendant expansions, and a platform row rides only with all.
	// Admin sensitivity filters in the same query; one round trip either way.
	sel := `
		select ` + secretColsQualified("s") + `,
		       coalesce(c.name, sy.name, l.name, '') as owner_name
		from secret s
		left join component c on s.component_id = c.id
		left join system    sy on s.system_id   = sy.id
		left join location  l on s.location_id  = l.id
		where (not s.admin_sensitive or $1)`
	var rows pgx.Rows
	// Both arms order the same way, by the label an operator reads with the
	// unlabelled last (D4, #613). Two statements is two chances to order
	// differently, which is why the ordering test drives this list rather than
	// assuming the arms agree.
	if read.All {
		rows, err = p.pool.Query(ctx, sel+` order by s.label nulls last, s.name`, canAdmin)
	} else {
		inclusive, excluded, selfIDs := arcScopeArgs(read)
		rows, err = p.pool.Query(ctx,
			arcScopeCTEs(2, 3)+sel+` and `+arcScopePredicate("s", 4)+` order by s.label nulls last, s.name`,
			canAdmin, inclusive, excluded, selfIDs)
	}
	if err != nil {
		return nil, fmt.Errorf("storage: list secrets: %w", err)
	}
	defer rows.Close()
	var out []Secret
	for rows.Next() {
		s, name, err := scanSecretListRow(rows, shapes)
		if err != nil {
			return nil, err
		}
		s.OwnerName = name
		out = append(out, *s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// The env-backed platform secrets follow the stored ones, under the same
	// scope and admin filter a stored platform secret meets (#2223).
	for _, name := range p.envSecretNames() {
		if e := p.envSecrets[name]; envSecretVisible(e, read, canAdmin) {
			out = append(out, e.asSecret())
		}
	}
	return out, nil
}

// DeleteSecret removes a secret by id, audited. The owner must be within the
// action scope (all for a platform secret); an unknown id or one out of read scope
// is the non-disclosing ErrSecretNotFound. canPlatform is the caller's
// platform:delete permission, required to remove a secret at the platform tier.
func (p *PG) DeleteSecret(ctx context.Context, actorID, ref string, read, action scope.Set, canAdmin, canPlatform bool) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin delete secret: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.secretForAction(ctx, tx, ref, read, action, canAdmin, canPlatform)
	if errors.Is(err, ErrSecretNotFound) {
		if envErr := p.refuseEnvSecret(ref, read, canAdmin); envErr != nil {
			return envErr
		}
	}
	if err != nil {
		return err
	}
	// Announced before the row goes, while the endpoints it served still match.
	if err := announceOutpostsOf(ctx, tx, secretUserOutpostsSQL, before.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from secret where id = $1`, before.ID); err != nil {
		if isForeignKeyViolation(err) {
			return ErrSecretInUse
		}
		return fmt.Errorf("storage: delete secret: %w", err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "delete", "secret", before.ID, auditSecret(before), nil); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: commit delete secret: %w", err)
	}
	return nil
}

// UpdateSecret replaces the given field values on a secret, re-sealing any
// secret fields, and patches its label, audited. Only those two change; name,
// type, and owner are fixed at creation, which matters here more than elsewhere
// because the sealed fields are bound to (owner, name, field) as AAD, so a
// relabel is emphatically not a rename and leaves every envelope decryptable. The map merges over the stored value: a field present in
// the map is set (a present-but-empty value seals an empty string), and an
// OMITTED field keeps its value. The console strips blank inputs before the
// call, so leaving a secret field blank there omits it (keeps the current
// value); a direct API client that means "keep" must omit the field, not send
// it empty. Requires the owner within the action scope; an unknown or
// out-of-scope id is ErrSecretNotFound. canPlatform is the caller's
// platform:update permission, required to edit a secret at the platform tier.
func (p *PG) UpdateSecret(ctx context.Context, actorID, ref string, patch SecretPatch, read, action scope.Set, canAdmin, canPlatform bool) (*Secret, error) {
	if p.secret == nil {
		return nil, ErrNoSecretProvider
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update secret: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row, shape, err := p.secretRowForAction(ctx, tx, ref, read, action, canAdmin, canPlatform)
	if errors.Is(err, ErrSecretNotFound) {
		if envErr := p.refuseEnvSecret(ref, read, canAdmin); envErr != nil {
			return nil, envErr
		}
	}
	if err != nil {
		return nil, err
	}
	// Lock the row and take its sealed value again under the lock: the patch
	// merges over that value, and the before-image (ADR-1442) is the row it
	// replaces, so neither may come from a read a concurrent update can pass.
	var locked []byte
	if err := tx.QueryRow(ctx, `select coalesce(label, ''), value from secret where id = $1 for update`, row.id).Scan(&row.label, &locked); err != nil {
		return nil, fmt.Errorf("storage: lock secret: %w", err)
	}
	if err := json.Unmarshal(locked, &row.value); err != nil {
		return nil, fmt.Errorf("storage: decode secret value: %w", err)
	}
	before := &Secret{
		ID: row.id, Name: row.name, Label: row.label, SecretType: row.secretType,
		OwnerKind: row.ownerKind, OwnerID: row.ownerID, version: secretVersion(row.id, row.value),
	}
	if err := shape.ValidateInput(patch.Fields); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSecretFieldInvalid, err)
	}
	// Seal the provided fields (same owner|name|field AAD) and merge over the
	// stored value, so the untouched fields are preserved. A label-only patch
	// seals nothing: sealFields over an empty map is a no-op, and the stored
	// envelopes are left exactly as they are.
	sealed, err := p.sealFields(ctx, shape, row.ownerKind, row.ownerID, row.name, patch.Fields)
	if err != nil {
		return nil, err
	}
	for k, v := range sealed {
		row.value[k] = v
	}
	valueJSON, err := json.Marshal(row.value)
	if err != nil {
		return nil, fmt.Errorf("storage: marshal secret value: %w", err)
	}
	setLabel, labelVal := labelPatch(patch.Label)
	s, err := scanSecretRow(tx.QueryRow(ctx, `
		update secret set
			value = $2,
			label = case when $4::boolean then $3 else label end,
			updated_at = now()
		where id = $1
		returning `+secretCols, row.id, valueJSON, labelVal, setLabel), shape)
	if err != nil {
		return nil, mapSecretWriteErr(err)
	}
	if s.OwnerName, err = arcOwnerName(ctx, tx, s.OwnerKind, s.OwnerID); err != nil {
		return nil, err
	}
	// A rotation reseals the value, which the task's secret version hashes; a
	// label edit leaves the worklist as it was.
	if len(patch.Fields) > 0 {
		if err := announceOutpostsOf(ctx, tx, secretUserOutpostsSQL, s.ID); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "secret", s.ID, auditSecret(before), auditSecret(s)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update secret: %w", err)
	}
	return s, nil
}

// RevealSecret decrypts a secret's fields for on-screen display, audited as a
// `reveal`. See decryptSecret for the mechanics.
func (p *PG) RevealSecret(ctx context.Context, actorID, ref string, read, action scope.Set, canAdmin bool) (map[string]string, error) {
	return p.decryptSecret(ctx, actorID, ref, "reveal", read, action, canAdmin)
}

// CopySecret decrypts a secret's fields for clipboard copy, audited as a `copy`.
// It is the same exposure as a reveal (the plaintext leaves the server), gated
// by the same secret:reveal capability, but recorded under a distinct verb so the
// audit trail tells a copy from an on-screen view.
func (p *PG) CopySecret(ctx context.Context, actorID, ref string, read, action scope.Set, canAdmin bool) (map[string]string, error) {
	return p.decryptSecret(ctx, actorID, ref, "copy", read, action, canAdmin)
}

// decryptSecret unseals a secret's fields and returns their plaintext, auditing
// the decrypt under verb. This is the real-crypto read path: secret fields are
// unsealed through the provider (the (owner, name, field) AAD must match),
// non-secret fields are returned as-is. Requires the owner within the action
// scope; an unknown or out-of-scope id is ErrSecretNotFound. Every decrypt is
// audited (no token cache in slice 1).
func (p *PG) decryptSecret(ctx context.Context, actorID, ref, verb string, read, action scope.Set, canAdmin bool) (map[string]string, error) {
	if p.secret == nil {
		return nil, ErrNoSecretProvider
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin %s secret: %w", verb, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Revealing reads a secret, it never writes at the platform tier, so the tier
	// permission does not apply here: the read/action scopes and the admin tier are
	// the whole gate. Passing true keeps the shared fetch from re-gating a read.
	row, shape, err := p.secretRowForAction(ctx, tx, ref, read, action, canAdmin, true)
	if errors.Is(err, ErrSecretNotFound) {
		// An env secret's value is the server's environment: it is never
		// handed back over the API (#2223).
		if envErr := p.refuseEnvSecret(ref, read, canAdmin); envErr != nil {
			return nil, envErr
		}
	}
	if err != nil {
		return nil, err
	}
	out, _, err := p.unsealSecretFields(ctx, row, shape)
	if err != nil {
		return nil, err
	}
	// The decrypt is audited against the secret's primary key, taken from the row
	// that was fetched, never against the reference the caller reached it by.
	secretID := row.id
	if err := writeAuditRes(ctx, tx, actorID, verb, "secret", secretID, nil, nil); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit %s secret: %w", verb, err)
	}
	return out, nil
}

// unsealSecretFields opens a secret row's fields: a secret field through the
// provider (the (owner, name, field) AAD must match), a non-secret one as
// stored. sealed lists the plaintext of the secret fields alone, what a caller
// that hands the fields on must mask wherever they could be echoed back.
func (p *PG) unsealSecretFields(ctx context.Context, row secretRow, shape secret.Shape) (fields map[string]string, sealed []string, err error) {
	fields = make(map[string]string, len(row.value))
	for _, f := range shape.Fields {
		raw, ok := row.value[f.Name]
		if !ok {
			continue
		}
		if !f.Secret {
			var v string
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, nil, fmt.Errorf("storage: decode secret field %q: %w", f.Name, err)
			}
			fields[f.Name] = v
			continue
		}
		var env secret.Envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, nil, fmt.Errorf("storage: decode envelope %q: %w", f.Name, err)
		}
		pt, err := secret.Open(ctx, p.secret, env, secretAAD(row.ownerKind, row.ownerID, row.name, f.Name))
		if err != nil {
			return nil, nil, fmt.Errorf("storage: unseal secret field %q: %w", f.Name, err)
		}
		fields[f.Name] = string(pt)
		sealed = append(sealed, string(pt))
	}
	return fields, sealed, nil
}

// --- cascade resolver --------------------------------------------------------

// ResolveSecrets returns the effective secrets for a component: every secret
// that resolves onto it down the structural cascade (platform -> location tree ->
// system tree -> component tree, deepest and most-specific winning), each masked,
// with the shadowed candidates included so the surface can teach the override.
// The component must be within the read scope (a secret that cascades from a
// broader tier is legitimately visible on a component the caller can see); an
// out-of-scope component is the non-disclosing ErrComponentNotFound.
func (p *PG) ResolveSecrets(ctx context.Context, componentID string, read scope.Set, canAdmin bool) ([]ResolvedSecret, error) {
	in, err := inScopeTree(ctx, p.pool, componentTable, componentID, read)
	if err != nil {
		return nil, err
	}
	if !in {
		return nil, ErrComponentNotFound
	}
	shapes, err := p.shapeIndex(ctx)
	if err != nil {
		return nil, err
	}
	// Admin-sensitive secrets are excluded before ranking when the caller lacks the
	// admin tier, so a hidden secret cannot be the winner an operator then cannot
	// see; the operator's effective view is over the visible candidates only.
	rows, err := p.pool.Query(ctx, resolveSecretsSQL, componentID, canAdmin)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve secrets: %w", err)
	}
	defer rows.Close()
	var out []ResolvedSecret
	for rows.Next() {
		var (
			r         ResolvedSecret
			ownerID   *string
			ownerName string
			rnk       int
			value     []byte
		)
		if err := rows.Scan(&r.ID, &r.Name, &r.Label, &r.SecretType, &r.SecretTypeID, &r.OwnerKind, &ownerID,
			&r.Band, &r.Depth, &rnk, &ownerName, &value); err != nil {
			return nil, fmt.Errorf("storage: scan resolved secret: %w", err)
		}
		r.OwnerID = ownerID
		r.OwnerName = ownerName
		r.Winner = rnk == 1
		r.Fields = maskValue(shapes[r.SecretType], value)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return p.withEnvCandidates(out, canAdmin), nil
}

// withEnvCandidates adds the env-backed platform secrets to a component's
// cascade (#2223): each sits at the platform band, wins when nothing nearer
// carries its name, and shows its masked fields as a stored one does. The
// component is already in the caller's read scope, as for a stored platform
// secret.
func (p *PG) withEnvCandidates(out []ResolvedSecret, canAdmin bool) []ResolvedSecret {
	if len(p.envSecrets) == 0 {
		return out
	}
	seen := map[string]bool{}
	for _, r := range out {
		seen[r.Name] = true
	}
	for _, name := range p.envSecretNames() {
		e := p.envSecrets[name]
		if e.typ.DefaultAdminSensitive && !canAdmin {
			continue
		}
		out = append(out, ResolvedSecret{
			ID: envSecretIDPrefix + e.Name, Name: e.Name, SecretType: e.typ.Name, SecretTypeID: e.typ.ID,
			OwnerKind: "platform", Band: 0, Winner: !seen[e.Name], Fields: e.maskedFields(),
		})
	}
	return out
}

// resolveSecretsSQL walks the three owner trees up from a component, tags each
// owner with its cascade band and depth, joins the secrets owned at those scopes,
// and ranks per name (highest band, then nearest depth wins). It returns the
// winner and every shadowed candidate, each with its owner's label. The
// CYCLE guards protect against a corrupted parent edge.
const resolveSecretsSQL = `
with recursive
target as (
    select id, location_id from component where id = $1
),
comp_chain(id, depth) as (
    select id, 0 from component where id = $1
    union all
    select c.parent_id, cc.depth + 1
    from component c join comp_chain cc on c.id = cc.id
    where c.parent_id is not null
) cycle id set comp_cyc using comp_path,
loc_chain(id, depth) as (
    select location_id, 0 from target where location_id is not null
    union all
    select l.parent_id, lc.depth + 1
    from location l join loc_chain lc on l.id = lc.id
    where l.parent_id is not null
) cycle id set loc_cyc using loc_path,
owners(owner_kind, owner_id, band, depth) as (
                select 'platform',  null::uuid, 0, 0
    union all   select 'location',  id,         1, depth from loc_chain
    union all   select 'component', id,         3, depth from comp_chain
),
ranked as (
    select s.id, s.name, coalesce(s.label, '') as label, (select st.name from secret_type st where st.id = s.secret_type) as secret_type, s.secret_type as secret_type_id, s.owner_kind, o.owner_id, o.band, o.depth, s.value,
           row_number() over (partition by s.name order by o.band desc, o.depth asc) as rnk
    from secret s
    join owners o
      on o.owner_kind = s.owner_kind
     and o.owner_id is not distinct from coalesce(s.component_id, s.system_id, s.location_id)
    where (not s.admin_sensitive or $2::boolean)
)
select r.id, r.name, r.label, r.secret_type, r.secret_type_id, r.owner_kind, r.owner_id, r.band, r.depth, r.rnk,
       coalesce(c.name, sy.name, l.name, '') as owner_name,
       r.value
from ranked r
left join component c on r.owner_kind = 'component' and c.id = r.owner_id
left join system    sy on r.owner_kind = 'system'   and sy.id = r.owner_id
left join location  l on r.owner_kind = 'location'  and l.id = r.owner_id
order by r.name, r.band desc, r.depth asc`

// --- helpers -----------------------------------------------------------------

// resolveSecretOwner turns an owner kind + optional name into the owning id,
// enforcing the create scope: a platform secret needs an all create scope; a
// scoped one resolves its owner in the matching tree through
// resolveCreateParentRef, the three-way split every row a write names takes
// (ADR-1964): within the create scope first (ruling 2, #627: ambiguity is
// judged inside create, so the resulting id is never one the caller could not
// otherwise reach), and only on refusal within ownerRead, the caller's read
// scope on the owner's tier, to pick the refusal (#3040). An owner that does
// not exist and one outside ownerRead are the one ErrSecretOwnerNotFound; one
// the caller may read but not create a secret on is ErrSecretForbidden.
// Returns a nil id for a platform owner.
func (p *PG) resolveSecretOwner(ctx context.Context, q querier, kind string, name *string, create, ownerRead scope.Set) (*string, error) {
	if kind == "platform" {
		if !create.All {
			return nil, fmt.Errorf("%w: %w", ErrSecretForbidden, ErrPlatformReach)
		}
		return nil, nil
	}
	if name == nil {
		return nil, ErrSecretOwnerNotFound
	}
	var (
		id  string
		err error
	)
	switch kind {
	case "component":
		var c *Component
		c, err = resolveCreateParentRef(ctx, q, componentConfig, *name, "secret", ownerRead, create)
		if c != nil {
			id = c.ID
		}
	case "location":
		var l *Location
		l, err = resolveCreateParentRef(ctx, q, locationConfig, *name, "secret", ownerRead, create)
		if l != nil {
			id = l.ID
		}
	default:
		return nil, ErrSecretOwnerNotFound
	}
	if err != nil {
		if errors.Is(err, ErrComponentForbidden) || errors.Is(err, ErrLocationForbidden) {
			return nil, ErrSecretForbidden
		}
		if errors.Is(err, ErrComponentNotFound) || errors.Is(err, ErrSystemNotFound) || errors.Is(err, ErrLocationNotFound) {
			return nil, ErrSecretOwnerNotFound
		}
		return nil, err
	}
	return &id, nil
}

// sealFields builds the stored value map: a secret field is sealed into its
// envelope (AAD-bound to owner|name|field), a non-secret field is stored as its
// plaintext scalar. Only fields the operator supplied are stored.
func (p *PG) sealFields(ctx context.Context, shape secret.Shape, ownerKind string, ownerID *string, name string, fields map[string]string) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(fields))
	for _, f := range shape.Fields {
		v, ok := fields[f.Name]
		if !ok {
			continue
		}
		if !f.Secret {
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("storage: encode secret field %q: %w", f.Name, err)
			}
			out[f.Name] = raw
			continue
		}
		env, err := secret.Seal(ctx, p.secret, []byte(v), secretAAD(ownerKind, ownerID, name, f.Name))
		if err != nil {
			return nil, fmt.Errorf("storage: seal secret field %q: %w", f.Name, err)
		}
		raw, err := json.Marshal(env)
		if err != nil {
			return nil, fmt.Errorf("storage: encode envelope %q: %w", f.Name, err)
		}
		out[f.Name] = raw
	}
	return out, nil
}

// secretAAD binds a sealed field to its owner arc, name, and field, so a
// ciphertext authenticates only in the exact row it was sealed for.
func secretAAD(ownerKind string, ownerID *string, name, field string) []byte {
	oid := "platform"
	if ownerID != nil {
		oid = *ownerID
	}
	return []byte(ownerKind + "|" + oid + "|" + name + "|" + field)
}

// arcColumns maps an owner kind + id to the three nullable arc columns, exactly
// one set for a scoped owner, all null for the platform singleton.
func arcColumns(kind string, id *string) (comp, sys, loc *string) {
	switch kind {
	case "component":
		return id, nil, nil
	case "system":
		return nil, id, nil
	case "location":
		return nil, nil, id
	}
	return nil, nil, nil
}

func ownerNameOf(name *string) string {
	if name == nil {
		return ""
	}
	return *name
}

// secretVersion is a secret's version: a digest of its id and its sealed value,
// never of the plaintext. A node reports it to say which value it holds, and an
// audit image carries it to say a value moved (ADR-1442) without ever carrying
// the value. A reseal changes it, because the seal is nonced.
func secretVersion(id string, value map[string]json.RawMessage) string {
	b, _ := json.Marshal(struct {
		ID    string                     `json:"id"`
		Value map[string]json.RawMessage `json:"value"`
	}{id, value})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// secretRow is the raw scanned secret plus its decoded value map, used by the
// action-scoped read paths (delete, reveal) before masking or unsealing.
type secretRow struct {
	id             string
	name           string
	label          string
	secretType     string
	version        string
	ownerKind      string
	ownerID        *string
	adminSensitive bool
	value          map[string]json.RawMessage
}

// secretForAction fetches a secret by id and enforces the read-then-action scope
// split on its owner, returning the masked Secret for the audit before-image.
func (p *PG) secretForAction(ctx context.Context, q querier, ref string, read, action scope.Set, canAdmin, canPlatform bool) (*Secret, error) {
	row, shape, err := p.secretRowForAction(ctx, q, ref, read, action, canAdmin, canPlatform)
	if err != nil {
		return nil, err
	}
	s := &Secret{
		ID: row.id, Name: row.name, Label: row.label, SecretType: row.secretType, OwnerKind: row.ownerKind, OwnerID: row.ownerID,
		AdminSensitive: row.adminSensitive,
		Fields:         maskValueMap(shape, row.value),
		version:        row.version,
	}
	return s, nil
}

// secretRowForAction is the shared fetch-and-scope-check: the secret is read
// (owner in read scope, else the non-disclosing not-found) then gated for the
// action (owner in action scope, else forbidden). A platform secret needs the
// all scope on each leg, plus the caller's platform permission for the action
// (canPlatform): the tier is install-wide, so scope alone does not carry it. Only
// the stored row knows its tier, which is why the permission is resolved by the
// API and passed in here rather than checked on the request body.
//
// ref is the secret's uuid or its name (#1133): `<name>`, or `<owner>/<name>`.
// A name resolves to the uuid first, among the secrets this caller may read
// (owner in read scope, and admin-sensitive only with the tier), so the split
// below then runs on the resolved row exactly as it does for a uuid, and a
// secret the caller cannot see is indistinguishable from one that is absent.
func (p *PG) secretRowForAction(ctx context.Context, q querier, ref string, read, action scope.Set, canAdmin, canPlatform bool) (secretRow, secret.Shape, error) {
	var (
		row            secretRow
		secType        string
		comp, sys, loc *string
		value          []byte
	)
	id, err := ownedIDByRef(ctx, q, secretOwned, ref, read, canAdmin)
	if err != nil {
		return secretRow{}, secret.Shape{}, err
	}
	err = q.QueryRow(ctx, `
		select id, name, coalesce(label, ''), (select st.name from secret_type st where st.id = secret.secret_type) as secret_type, owner_kind, component_id, system_id, location_id, admin_sensitive, value
		from secret where id = $1`, id).
		Scan(&row.id, &row.name, &row.label, &secType, &row.ownerKind, &comp, &sys, &loc, &row.adminSensitive, &value)
	if errors.Is(err, pgx.ErrNoRows) {
		return secretRow{}, secret.Shape{}, ErrSecretNotFound
	}
	if err != nil {
		return secretRow{}, secret.Shape{}, fmt.Errorf("storage: get secret: %w", err)
	}
	row.ownerID = firstNonNil(comp, sys, loc)
	row.secretType = secType
	if err := json.Unmarshal(value, &row.value); err != nil {
		return secretRow{}, secret.Shape{}, fmt.Errorf("storage: decode secret value: %w", err)
	}
	row.version = secretVersion(row.id, row.value)
	if ok, err := p.secretOwnerInScope(ctx, q, row.ownerKind, row.ownerID, read); err != nil {
		return secretRow{}, secret.Shape{}, err
	} else if !ok {
		return secretRow{}, secret.Shape{}, ErrSecretNotFound
	}
	// An admin-sensitive secret is invisible to a caller without the admin tier:
	// non-disclosing not-found, so its existence does not leak, exactly like an
	// out-of-read-scope row.
	if row.adminSensitive && !canAdmin {
		return secretRow{}, secret.Shape{}, ErrSecretNotFound
	}
	if row.ownerKind == "platform" && !canPlatform {
		return secretRow{}, secret.Shape{}, fmt.Errorf("%w: %w", ErrSecretForbidden, ErrPlatformForbidden)
	}
	if row.ownerKind == "platform" && !action.All {
		return secretRow{}, secret.Shape{}, fmt.Errorf("%w: %w", ErrSecretForbidden, ErrPlatformReach)
	}
	if ok, err := p.secretOwnerInScope(ctx, q, row.ownerKind, row.ownerID, action); err != nil {
		return secretRow{}, secret.Shape{}, err
	} else if !ok {
		return secretRow{}, secret.Shape{}, ErrSecretForbidden
	}
	st, err := p.GetSecretType(ctx, secType)
	if err != nil {
		return secretRow{}, secret.Shape{}, err
	}
	return row, st.Shape(), nil
}

// secretOwnerInScope reports whether a secret's owner falls within a scope set:
// a platform secret needs the all scope; a scoped one defers to the owner tree.
func (p *PG) secretOwnerInScope(ctx context.Context, q querier, kind string, id *string, set scope.Set) (bool, error) {
	if kind == "platform" {
		return set.All, nil
	}
	if id == nil {
		return false, nil
	}
	tbl, ok := scopeKindTable(kind)
	if !ok {
		return false, nil
	}
	return inScopeTree(ctx, q, tbl, *id, set)
}

// shapeIndex loads every secret_type shape keyed by name, for masking a batch of
// resolved or listed secrets without a query per row.
func (p *PG) shapeIndex(ctx context.Context) (map[string]secret.Shape, error) {
	types, err := p.ListSecretTypes(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]secret.Shape, len(types))
	for _, st := range InEffect(types, func(t SecretType) (string, string) { return t.Namespace, t.Name }) {
		out[st.Name] = st.Shape()
	}
	return out, nil
}

// maskValue turns a raw jsonb value into masked display fields in shape order:
// a secret field renders as the mask, a non-secret field as its plaintext.
func maskValue(shape secret.Shape, value []byte) []ResolvedField {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(value, &m); err != nil {
		return nil
	}
	return maskValueMap(shape, m)
}

func maskValueMap(shape secret.Shape, m map[string]json.RawMessage) []ResolvedField {
	out := make([]ResolvedField, 0, len(shape.Fields))
	for _, f := range shape.Fields {
		raw, ok := m[f.Name]
		if !ok {
			continue
		}
		rf := ResolvedField{Name: f.Name, Secret: f.Secret, Value: secret.Masked}
		if !f.Secret {
			var v string
			_ = json.Unmarshal(raw, &v)
			rf.Value = v
		}
		out = append(out, rf)
	}
	return out
}

func firstNonNil(vals ...*string) *string {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

// scanSecretRow scans a CREATE returning-row into a masked Secret.
func scanSecretRow(row pgx.Row, shape secret.Shape) (*Secret, error) {
	var (
		s              Secret
		comp, sys, loc *string
		value          []byte
	)
	if err := row.Scan(&s.ID, &s.Name, &s.Label, &s.SecretType, &s.SecretTypeID, &s.OwnerKind, &comp, &sys, &loc, &value, &s.CreatedAt, &s.UpdatedAt, &s.AdminSensitive); err != nil {
		return nil, err
	}
	s.OwnerID = firstNonNil(comp, sys, loc)
	s.Fields = maskValue(shape, value)
	var sealed map[string]json.RawMessage
	if err := json.Unmarshal(value, &sealed); err != nil {
		return nil, fmt.Errorf("storage: decode secret value: %w", err)
	}
	s.version = secretVersion(s.ID, sealed)
	return &s, nil
}

func scanSecretListRow(row pgx.Row, shapes map[string]secret.Shape) (*Secret, string, error) {
	var (
		s              Secret
		comp, sys, loc *string
		value          []byte
		ownerName      string
	)
	if err := row.Scan(&s.ID, &s.Name, &s.Label, &s.SecretType, &s.SecretTypeID, &s.OwnerKind, &comp, &sys, &loc, &value, &s.CreatedAt, &s.UpdatedAt, &s.AdminSensitive, &ownerName); err != nil {
		return nil, "", err
	}
	s.OwnerID = firstNonNil(comp, sys, loc)
	s.Fields = maskValue(shapes[s.SecretType], value)
	return &s, ownerName, nil
}

func secretColsQualified(alias string) string {
	return alias + ".id, " + alias + ".name, coalesce(" + alias + ".label, ''), (select st.name from secret_type st where st.id = " + alias + ".secret_type) as secret_type, " + alias + ".secret_type as secret_type_id, " + alias + ".owner_kind, " +
		alias + ".component_id, " + alias + ".system_id, " + alias + ".location_id, " +
		alias + ".value, " + alias + ".created_at, " + alias + ".updated_at, " + alias + ".admin_sensitive"
}

// auditSecret is the audit projection: metadata and the value's version (a
// digest of the sealed value, so a row shows that the value moved), never the
// value, sealed or plain.
func auditSecret(s *Secret) map[string]any {
	return map[string]any{
		"version":     s.version,
		"name":        s.Name,
		"label":       s.Label,
		"secret_type": s.SecretType,
		"owner_kind":  s.OwnerKind,
		"owner_id":    s.OwnerID,
	}
}

func mapSecretWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ErrSecretExists
		case "23503":
			return ErrUnknownSecretType
		}
	}
	return fmt.Errorf("storage: secret write: %w", err)
}

// outpostSecretFields unseals a secret's fields by name for worklist delivery
// (#814), with the secret's version: a driver task's secret inputs must reach
// the placed outpost as usable credentials, so the server unseals them into the
// per-outpost worklist reply (the outpost's NATS grant is the isolation boundary).
// It is a one-element call of outpostSecrets, which carries the delivery rules.
func (p *PG) outpostSecretFields(ctx context.Context, name, componentID string) (map[string]string, string, error) {
	got, err := p.outpostSecretShapedOne(ctx, name, componentID)
	return got.fields, got.version, err
}

// outpostSecretShaped is outpostSecretFields with the secret row and the secret
// type's shape, which says which of the unsealed fields are the secret ones (a
// password, not the username beside it).
func (p *PG) outpostSecretShaped(ctx context.Context, name, componentID string) (map[string]string, *secretRow, secret.Shape, error) {
	got, err := p.outpostSecretShapedOne(ctx, name, componentID)
	return got.fields, got.row, got.shape, err
}

func (p *PG) outpostSecretShapedOne(ctx context.Context, name, componentID string) (outpostSecret, error) {
	got, err := p.outpostSecrets(ctx, []outpostSecretRef{{name, componentID}})
	if err != nil {
		return outpostSecret{}, err
	}
	return got[0], got[0].err
}

// outpostSecretRef is one secret an outpost needs: the name an endpoint's input
// references, and the endpoint's component ("" for none).
type outpostSecretRef struct{ name, componentID string }

// outpostSecret is one reference resolved: the unsealed fields, the secret's
// version (a digest of its stored, sealed value and id, which a rotation moves
// and which carries nothing derived from the plaintext of a secret field: the
// #1056 connection fingerprint), its row and its type's shape. err is the
// reference's absence, ErrSecretNotFound or *ErrAmbiguousName, and the rest is
// empty.
type outpostSecret struct {
	fields  map[string]string
	version string
	row     *secretRow
	shape   secret.Shape
	err     error
}

// outpostSecrets resolves and unseals many references in one statement, in the
// order given (#1581): an outpost's worklist needs one per (reference, component)
// pair, and a resolve each made a large site's pull cost a thousand
// statements. Delivery is confined to a secret that CASCADES onto the
// reference's own component (outpostSecretsSQL): the attach scoped the reference
// to the operator, and this re-check keeps a rename or a name collision from
// drifting an outpost onto a secret its component does not own. There is no
// per-pull audit row (the outpost re-pulls at heartbeat pace, and a row per pull
// would bury the log; the attach was the audited operator action) and no
// admin-sensitivity gate (that was the attach's job). A name that resolves to
// nothing the component owns is ErrSecretNotFound on that element; one that
// resolves to more than one candidate refuses rather than guessing
// (*ErrAmbiguousName). The uuid-stable binding that removes the name-drift
// class is #820. The returned error is a real failure (no key provider, a DB
// error, an envelope that will not open), never absence.
func (p *PG) outpostSecrets(ctx context.Context, refs []outpostSecretRef) ([]outpostSecret, error) {
	out := make([]outpostSecret, len(refs))
	if len(refs) == 0 {
		return out, nil
	}
	if p.secret == nil {
		return nil, ErrNoSecretProvider
	}
	names, comps := make([]string, len(refs)), make([]string, len(refs))
	for i, r := range refs {
		names[i], comps[i] = r.name, r.componentID
	}
	rows, err := p.pool.Query(ctx, outpostSecretsSQL, names, comps)
	if err != nil {
		return nil, fmt.Errorf("storage: outpost secrets: %w", err)
	}
	defer rows.Close()
	type candidate struct {
		row      secretRow
		typeName string
	}
	found := make([][]candidate, len(refs))
	for rows.Next() {
		var i int
		var c candidate
		if err := rows.Scan(&i, &c.row.id, &c.row.name, &c.row.ownerKind, &c.row.ownerID, &c.row.value, &c.typeName); err != nil {
			return nil, fmt.Errorf("storage: scan outpost secret: %w", err)
		}
		found[i] = append(found[i], c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: outpost secrets: %w", err)
	}
	var shapes map[string]secret.Shape
	opened := map[string]outpostSecret{} // secret id -> its unsealed fields, version, row and shape
	for i, cs := range found {
		switch {
		case len(cs) == 0:
			// Nothing stored covers the reference: the environment's platform
			// secret of that name does, as a stored platform one would (#2223).
			if e := p.envSecretNamed(refs[i].name); e != nil {
				row := secretRow{id: envSecretIDPrefix + e.Name, name: e.Name, secretType: e.typ.Name, version: e.version, ownerKind: "platform"}
				out[i] = outpostSecret{fields: e.Fields, version: e.version, row: &row, shape: e.shape}
				continue
			}
			out[i].err = ErrSecretNotFound
			continue
		case len(cs) > 1:
			out[i].err = &ErrAmbiguousName{Kind: "secret", Ref: refs[i].name}
			continue
		}
		// Components sharing a location's or the platform's secret unseal it once.
		if got, ok := opened[cs[0].row.id]; ok {
			out[i] = got
			continue
		}
		if shapes == nil {
			if shapes, err = p.shapeIndex(ctx); err != nil {
				return nil, err
			}
		}
		row := cs[0].row
		shape, ok := shapes[cs[0].typeName]
		if !ok {
			return nil, fmt.Errorf("storage: outpost secret %q: unknown secret type %q", row.name, cs[0].typeName)
		}
		fields, _, err := p.unsealSecretFields(ctx, row, shape)
		if err != nil {
			return nil, fmt.Errorf("storage: outpost secret %q: %w", row.name, err)
		}
		out[i] = outpostSecret{fields: fields, version: secretVersion(row.id, row.value), row: &row, shape: shape}
		opened[row.id] = out[i]
	}
	return out, nil
}

// outpostSecretsSQL returns, for each (name, component) reference ($1, $2 in
// step), every secret of that name that cascades onto THAT component, the same
// cascade resolveSecretsSQL ranks: platform always covers; a location owner
// covers when it is in the component's location chain; a component owner
// covers when it is the component or an ancestor of it. A secret has no system
// band (a credential's owner is never the room a device serves), so a
// system-owned secret never covers. Each chain row carries the component it
// was walked up from (target), and a candidate joins only its own reference's
// target, so the chains run once for the whole batch and a sibling's chain
// never covers a component. The CYCLE guards protect against a corrupted
// parent edge.
const outpostSecretsSQL = `
with recursive
want(ord, name, component_id) as (
    select k.ord - 1, k.name, nullif(k.comp, '')::uuid
    from unnest($1::text[], $2::text[]) with ordinality as k(name, comp, ord)
),
targets as (
    select c.id, c.location_id from component c where c.id in (select component_id from want)
),
comp_chain(target, id) as (
    select id, id from targets
    union all
    select cc.target, c.parent_id
    from component c join comp_chain cc on c.id = cc.id
    where c.parent_id is not null
) cycle target, id set comp_cyc using comp_path,
loc_chain(target, id) as (
    select id, location_id from targets where location_id is not null
    union all
    select lc.target, l.parent_id
    from location l join loc_chain lc on l.id = lc.id
    where l.parent_id is not null
) cycle target, id set loc_cyc using loc_path
select w.ord, s.id, s.name, s.owner_kind,
    coalesce(s.component_id::text, s.system_id::text, s.location_id::text),
    s.value, st.name
from want w
join secret s on s.name = w.name
join secret_type st on st.id = s.secret_type
where s.owner_kind = 'platform'
   or (s.owner_kind = 'component' and exists (
        select 1 from comp_chain cc where cc.target = w.component_id and cc.id = s.component_id))
   or (s.owner_kind = 'location' and exists (
        select 1 from loc_chain lc where lc.target = w.component_id and lc.id = s.location_id))`

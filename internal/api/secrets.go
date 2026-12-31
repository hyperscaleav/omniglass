package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

// secretFieldBody is one field as displayed: its value is the plaintext for a
// non-secret field and the fixed mask for a secret one. The plaintext of a
// secret field never crosses this boundary in slice 1 (no reveal endpoint yet).
type secretFieldBody struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Secret bool   `json:"secret" doc:"Whether the field is encrypted at rest and masked here"`
}

// secretTypeFieldBody is one member of a secret_type shape.
type secretTypeFieldBody struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Secret bool   `json:"secret"`
	Origin string `json:"origin" doc:"operator (set at creation) or lifecycle (filled by the secret's own machinery)"`
}

type secretTypeBody struct {
	ID                    string                `json:"id" doc:"The secret type's uuid, the stable handle that survives a rename"`
	Name                  string                `json:"name" doc:"The name an operator reads and types; renameable"`
	Label                 string                `json:"label"`
	Namespace             string                `json:"namespace" doc:"The namespace the row lives in: builtin for the platform's shipped rows, local for the operator's (ADR-0318). Its address is /<collection>/{namespace}/{name}"`
	Official              bool                  `json:"official"`
	DefaultAdminSensitive bool                  `json:"default_admin_sensitive" doc:"The admin_sensitive value the create form seeds for this type"`
	Fields                []secretTypeFieldBody `json:"fields"`
}

// secretBody is the wire shape of a stored secret, fields masked.
type secretBody struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Label          string            `json:"label,omitempty" doc:"The friendly string an operator reads; absent when unset, and a surface with none renders the name verbatim"`
	SecretType     string            `json:"secret_type" doc:"The secret_type name"`
	SecretTypeID   string            `json:"secret_type_id" doc:"The secret_type's uuid, the stable form of secret_type"`
	OwnerKind      string            `json:"owner_kind"`
	OwnerID        *string           `json:"owner_id,omitempty" doc:"The owning entity's id, the canonical handle; absent for a global owner"`
	OwnerName      string            `json:"owner_name,omitempty"`
	AdminSensitive bool              `json:"admin_sensitive" doc:"When true, only a caller with the admin tier where this secret is owned may see or reveal it; a platform one needs it over everything"`
	Fields         []secretFieldBody `json:"fields" doc:"The masked fields; empty for an env secret, whose value never leaves the server"`
	Source         string            `json:"source" enum:"stored,env" doc:"Where the secret comes from: stored (sealed in the database) or env (declared by the server's OMNIGLASS_SECRET__ environment, read at boot and never written); an env secret is changed by its variable, not the API"`
	SourceVar      string            `json:"source_var,omitempty" doc:"The environment variable that declares an env secret; absent for a stored one"`
}

func toSecretFieldBodies(fs []storage.ResolvedField) []secretFieldBody {
	out := make([]secretFieldBody, 0, len(fs))
	for _, f := range fs {
		out = append(out, secretFieldBody{Name: f.Name, Value: f.Value, Secret: f.Secret})
	}
	return out
}

func toSecretBody(s *storage.Secret) secretBody {
	return secretBody{
		ID: s.ID, Name: s.Name, Label: s.Label, SecretType: s.SecretType, SecretTypeID: s.SecretTypeID,
		OwnerKind: s.OwnerKind, OwnerID: s.OwnerID, OwnerName: s.OwnerName,
		AdminSensitive: s.AdminSensitive,
		Fields:         toSecretFieldBodies(s.Fields),
		Source:         secretSource(s.Source),
		SourceVar:      s.SourceVar,
	}
}

// secretSource is the wire source: a stored secret's is empty in storage.
func secretSource(src string) string {
	if src == "" {
		return storage.SecretSourceStored
	}
	return src
}

type listSecretTypesOutput struct {
	Body struct {
		SecretTypes []secretTypeBody `json:"secret_types"`
	}
}

type listSecretsOutput struct {
	Body struct {
		Secrets []secretBody `json:"secrets"`
	}
}

type secretOutput struct {
	Body secretBody
}

type createSecretInput struct {
	Body struct {
		Name           string            `json:"name" minLength:"1" maxLength:"100" pattern:"^[a-z0-9][a-z0-9-]*$" doc:"The cascade name (lowercase letters, digits, and hyphens); unique per owner"`
		Label          string            `json:"label,omitempty" maxLength:"200" doc:"What an operator reads in lists and pickers (Polling community); omit to fall back to the name"`
		SecretType     string            `json:"secret_type" minLength:"1" doc:"A secret_type id"`
		OwnerKind      string            `json:"owner_kind" enum:"platform,location,component" doc:"Which tier owns this secret (the system band is retired, ADR-0052)"`
		Owner          *string           `json:"owner,omitempty" doc:"The owning entity's name; omit for a platform secret"`
		AdminSensitive *bool             `json:"admin_sensitive,omitempty" doc:"Admin-only visibility; omit to use the type default. Setting true requires the admin tier over the owner"`
		Fields         map[string]string `json:"fields" doc:"The operator field map, validated against the type shape"`
	}
}

// secretIDInput is the secret reference every per-secret route takes (#1133,
// ADR-1133). A secret's name is unique within its owner, and the cascade makes
// one name at several owners the ordinary case (a room overriding the platform),
// so a bare name resolves only where exactly one secret the caller can see
// carries it, and the owner-qualified form is the one that always does.
type secretIDInput struct {
	Secret string `path:"secret" doc:"The secret: its name, or <owner>/<name> where more than one you can see shares it (the owner by name, dotted address or uuid, or $platform), or its uuid. The slash is percent-encoded in a URL, as the CLI does" example:"demo-panel-login"`
}

type updateSecretInput struct {
	Secret string `path:"secret" doc:"The secret: its name, or <owner>/<name> where more than one you can see shares it (the owner by name, dotted address or uuid, or $platform), or its uuid. The slash is percent-encoded in a URL, as the CLI does" example:"demo-panel-login"`
	Body   struct {
		Fields map[string]string `json:"fields,omitempty" doc:"The field values to replace; an omitted field keeps its value"`
		Label  *string           `json:"label,omitempty" maxLength:"200" doc:"A new label; an empty string clears it, and the surface falls back to the name. Omit to leave it alone"`
	}
}

type revealSecretOutput struct {
	Body struct {
		Fields map[string]string `json:"fields" doc:"The decrypted field values, keyed by field name"`
	}
}

// registerSecretRoutes wires the secret surface: the shape catalog, the
// all-scope admin directory, and scoped create/delete. Read (masked) rides the
// viewer floor; create and delete are gated by the sensitive secret:create /
// secret:delete.
// secretAdmin is where the caller holds the secret action at the admin tier
// (secret:<action>:admin), which admin and owner reach via secret:> / >: the
// scope of the grants whose role carries it, as scopeFor resolves the action
// itself (ADR-4501). It gates admin-sensitive secrets: one may be seen, revealed,
// updated, deleted, created or bound only where it covers the secret's owner.
func (a *authenticator) secretAdmin(ctx context.Context, action string) scope.Set {
	return a.scopeFor(ctx, "secret", action, "admin")
}

// secretBind is the caller's right over a secret it binds to a target (an
// endpoint's attach or edit, a preview, a plan, a simulated system or fleet, a
// notification target, the mail relay): the secret read scope a reference
// resolves under, the secret:bind scope it may be bound under, and where the
// bind is held at the admin tier, for an admin-sensitive one. Every such write
// makes the server or an outpost send the plaintext wherever the target points, without the caller ever
// seeing it, so it is its own action, distinct from reveal (#2047). An agent
// acting for its person holds the person's bind: binding is never plaintext
// out, so the agent ceiling (#1179) leaves it.
func (a *authenticator) secretBind(ctx context.Context) storage.SecretUse {
	return storage.SecretUse{Read: a.scopeFor(ctx, "secret", "read"), Bind: a.scopeFor(ctx, "secret", "bind"), Admin: a.secretAdmin(ctx, "bind")}
}

// resolvedSecretBody is one entry in a component's effective-secrets cascade. Its
// fields are MASKED exactly as the directory masks them: this surface answers
// which secret applies to a device and where it comes from, never what it
// contains. Plaintext stays behind the audited reveal.
type resolvedSecretBody struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Label        string            `json:"label,omitempty" doc:"The friendly string an operator reads; absent when unset"`
	SecretType   string            `json:"secret_type" doc:"The secret_type name"`
	SecretTypeID string            `json:"secret_type_id" doc:"The secret_type's uuid"`
	OwnerKind    string            `json:"owner_kind"`
	OwnerID      *string           `json:"owner_id,omitempty" doc:"The owning entity's id, the canonical handle; absent for a platform owner, and for an owner the caller may not read (its tier's read scope): the value still cascades"`
	OwnerName    string            `json:"owner_name,omitempty" doc:"The owning entity's name; absent where owner_id is"`
	Band         int               `json:"band" doc:"Cascade tier: 0 platform, 1 location, 3 component"`
	Depth        int               `json:"depth" doc:"Distance up the tier's tree from the component (0 nearest)"`
	Winner       bool              `json:"winner" doc:"True for the resolved secret; false for a shadowed candidate"`
	Fields       []secretFieldBody `json:"fields"`
}

type effectiveSecretsInput struct {
	Name string `path:"name" doc:"The component's name, or a dotted address (e.g. boi.17c.415a.$comp.display-1)"`
}

type effectiveSecretsOutput struct {
	Body struct {
		Secrets []resolvedSecretBody `json:"secrets"`
	}
}

func registerSecretRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID: "effective-secrets",
		Method:      http.MethodGet,
		Path:        "/components/{name}/effective-secrets",
		Summary:     "Effective secrets for a component",
		Description: "Resolves the secrets that cascade onto a component (platform -> location -> component), with the winner and the shadowed candidates it overrode. There is NO system band: a secret is device-facing, and the room a component happens to serve is the wrong owner for a credential the device itself answers with. Fields are masked, as in the directory; plaintext is only ever the audited reveal. Gated by secret:read, which the viewer floor does not carry, and admin-sensitive secrets appear only where the caller holds the admin tier over their owner.",
	}, "secret", "read"), func(ctx context.Context, in *effectiveSecretsInput) (*effectiveSecretsOutput, error) {
		comp, err := gw.GetComponent(ctx, in.Name, a.scopeFor(ctx, "component", "read"))
		if err != nil {
			return nil, mapComponentErr(err)
		}
		resolved, err := gw.ResolveSecrets(ctx, comp.ID, a.scopeFor(ctx, "secret", "read"), a.secretAdmin(ctx, "read"))
		if err != nil {
			return nil, mapSecretErr(err)
		}
		kinds, ids := make([]string, len(resolved)), make([]*string, len(resolved))
		for i := range resolved {
			kinds[i], ids[i] = resolved[i].OwnerKind, resolved[i].OwnerID
		}
		rel, err := a.relatedReadsFor(ctx, gw, ownerRefs(kinds, ids))
		if err != nil {
			return nil, mapSecretErr(err)
		}
		out := &effectiveSecretsOutput{}
		out.Body.Secrets = make([]resolvedSecretBody, 0, len(resolved))
		for i := range resolved {
			r := &resolved[i]
			fields := make([]secretFieldBody, 0, len(r.Fields))
			for _, f := range r.Fields {
				fields = append(fields, secretFieldBody{Name: f.Name, Value: f.Value, Secret: f.Secret})
			}
			b := resolvedSecretBody{
				ID: r.ID, Name: r.Name, Label: r.Label, SecretType: r.SecretType, SecretTypeID: r.SecretTypeID,
				OwnerKind: r.OwnerKind, OwnerID: r.OwnerID, OwnerName: r.OwnerName,
				Band: r.Band, Depth: r.Depth, Winner: r.Winner, Fields: fields,
			}
			rel.keepOwner(b.OwnerKind, &b.OwnerID, &b.OwnerName)
			out.Body.Secrets = append(out.Body.Secrets, b)
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-secret-types",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/secret-types",
		Summary:     "List secret types",
		Description: "Lists the secret_type shapes a secret can take, for the create form. Gated by secret:read.",
	}, "secret", "read"), func(ctx context.Context, _ *struct{}) (*listSecretTypesOutput, error) {
		types, err := gw.ListSecretTypes(ctx)
		if err != nil {
			return nil, huma.Error500InternalServerError("list secret types")
		}
		out := &listSecretTypesOutput{}
		out.Body.SecretTypes = make([]secretTypeBody, 0, len(types))
		for _, st := range types {
			b := secretTypeBody{ID: st.ID, Name: st.Name, Label: st.Label, Official: st.Official, Namespace: catalogNamespaceOf(st.Official), DefaultAdminSensitive: st.DefaultAdminSensitive}
			for _, f := range st.Fields {
				b.Fields = append(b.Fields, secretTypeFieldBody{Name: f.Name, Type: f.Type, Secret: f.Secret, Origin: string(f.Origin)})
			}
			out.Body.SecretTypes = append(out.Body.SecretTypes, b)
		}
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "list-secrets",
		Extensions:  mcpExposed(),
		Method:      http.MethodGet,
		Path:        "/secrets",
		Summary:     "List secrets",
		Description: "Lists the secrets the caller may see, with masked fields, filtered to the read scope; admin-sensitive secrets appear only where the caller holds the admin tier over their owner. Gated by secret:read, which the viewer floor does not carry (secret is a sensitive resource).",
	}, "secret", "read"), func(ctx context.Context, _ *struct{}) (*listSecretsOutput, error) {
		secrets, err := gw.ListSecrets(ctx, a.scopeFor(ctx, "secret", "read"), a.secretAdmin(ctx, "read"))
		if err != nil {
			return nil, mapSecretErr(err)
		}
		out := &listSecretsOutput{}
		out.Body.Secrets = make([]secretBody, 0, len(secrets))
		for i := range secrets {
			out.Body.Secrets = append(out.Body.Secrets, toSecretBody(&secrets[i]))
		}
		return out, nil
	})

	huma.Register(api, a.platformGated(a.gated(huma.Operation{
		OperationID:   "create-secret",
		Extensions:    plaintext(),
		Method:        http.MethodPost,
		Path:          "/secrets",
		DefaultStatus: http.StatusCreated,
		Summary:       "Create a secret",
		Description:   "Seals a secret at an owner scope. Fields are validated and encrypted against the type shape. An owner the caller cannot read (its read on the owner's tier) answers the 422 an owner that does not exist gets, and one it can read but may not create a secret on is a 403. Gated by secret:create, plus platform:create when owner_kind is platform (the install-wide tier).",
	}, "secret", "create"), "create"), func(ctx context.Context, in *createSecretInput) (*secretOutput, error) {
		// The body says which tier the write lands at, so the tier gate runs here.
		if in.Body.OwnerKind == platformTier {
			if err := a.requirePlatform(ctx, "create"); err != nil {
				return nil, err
			}
		}
		s, err := gw.CreateSecret(ctx, actorID(ctx), storage.SecretSpec{
			Name:           in.Body.Name,
			Label:          in.Body.Label,
			SecretType:     in.Body.SecretType,
			OwnerKind:      in.Body.OwnerKind,
			OwnerName:      in.Body.Owner,
			AdminSensitive: in.Body.AdminSensitive,
			Fields:         in.Body.Fields,
			OwnerRead:      a.ownerReadFor(ctx, in.Body.OwnerKind),
		}, a.scopeFor(ctx, "secret", "create"), a.secretAdmin(ctx, "create"))
		if err != nil {
			if e := platformRowForbidden(err, "secret", "create"); e != nil {
				return nil, e
			}
			return nil, mapSecretErr(err)
		}
		return &secretOutput{Body: toSecretBody(s)}, nil
	})

	huma.Register(api, a.platformGated(a.gated(huma.Operation{
		OperationID: "update-secret",
		Extensions:  plaintext(),
		Method:      http.MethodPatch,
		Path:        "/secrets/{secret}",
		Summary:     "Update a secret",
		Description: "Replaces the given field values on a secret, re-sealing secret fields, and patches its label. Only those change; name, type, and owner are fixed at creation. An omitted field keeps its value, an omitted label leaves it alone, and an empty label clears it. Gated by secret:update, plus platform:update when the secret sits at the platform tier.",
	}, "secret", "update"), "update"), func(ctx context.Context, in *updateSecretInput) (*secretOutput, error) {
		// Only the stored row knows its tier, so the resolved permission rides with
		// the call and the Gateway applies it beside the scope split.
		s, err := gw.UpdateSecret(ctx, actorID(ctx), in.Secret, storage.SecretPatch{Fields: in.Body.Fields, Label: in.Body.Label},
			a.scopeFor(ctx, "secret", "read"), a.scopeFor(ctx, "secret", "update"),
			a.secretAdmin(ctx, "update"), a.canPlatform(ctx, "update"))
		if err != nil {
			if e := platformRowForbidden(err, "secret", "update"); e != nil {
				return nil, e
			}
			return nil, mapSecretErr(err)
		}
		return &secretOutput{Body: toSecretBody(s)}, nil
	})

	huma.Register(api, a.platformGated(a.gated(removes(removalHard, huma.Operation{
		OperationID:   "delete-secret",
		Method:        http.MethodDelete,
		Path:          "/secrets/{secret}",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Delete a secret",
		Description:   "Removes a secret, by name or uuid. Gated by secret:delete, plus platform:delete when the secret sits at the platform tier; read and delete scopes on the owner drive the 404 versus 403 split.",
	}), "secret", "delete"), "delete"), func(ctx context.Context, in *secretIDInput) (*struct{}, error) {
		if err := gw.DeleteSecret(ctx, actorID(ctx), in.Secret,
			a.scopeFor(ctx, "secret", "read"), a.scopeFor(ctx, "secret", "delete"),
			a.secretAdmin(ctx, "delete"), a.canPlatform(ctx, "delete")); err != nil {
			if e := platformRowForbidden(err, "secret", "delete"); e != nil {
				return nil, e
			}
			return nil, mapSecretErr(err)
		}
		return nil, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "reveal-secret",
		Extensions:  plaintext(),
		Method:      http.MethodPost,
		Path:        "/secrets/{secret}:reveal",
		Summary:     "Reveal a secret's plaintext",
		Description: "Decrypts and returns a secret's field values, auditing the decrypt. Gated by secret:reveal at the caller's scope; an admin-sensitive secret additionally needs the admin tier (secret:reveal:admin) over its owner, so a scoped operator reveals device secrets but never a platform credential.",
	}, "secret", "reveal"), func(ctx context.Context, in *secretIDInput) (*revealSecretOutput, error) {
		fields, err := gw.RevealSecret(ctx, actorID(ctx), in.Secret,
			a.scopeFor(ctx, "secret", "read"), a.scopeFor(ctx, "secret", "reveal"), a.secretAdmin(ctx, "reveal"))
		if err != nil {
			return nil, mapSecretErr(err)
		}
		out := &revealSecretOutput{}
		out.Body.Fields = fields
		return out, nil
	})

	huma.Register(api, a.gated(huma.Operation{
		OperationID: "copy-secret",
		Extensions:  plaintext(),
		Method:      http.MethodPost,
		Path:        "/secrets/{secret}:copy",
		Summary:     "Decrypt a secret for clipboard copy",
		Description: "Decrypts and returns a secret's field values for a clipboard copy, audited under the copy verb (distinct from an on-screen reveal). Same exposure and the same secret:reveal gate as reveal.",
	}, "secret", "reveal"), func(ctx context.Context, in *secretIDInput) (*revealSecretOutput, error) {
		fields, err := gw.CopySecret(ctx, actorID(ctx), in.Secret,
			a.scopeFor(ctx, "secret", "read"), a.scopeFor(ctx, "secret", "reveal"), a.secretAdmin(ctx, "reveal"))
		if err != nil {
			return nil, mapSecretErr(err)
		}
		out := &revealSecretOutput{}
		out.Body.Fields = fields
		return out, nil
	})

}

// mapSecretErr translates the gateway's secret sentinels into HTTP status.
func mapSecretErr(err error) error {
	if refErr, ok := mapRefErr(err); ok {
		return refErr
	}
	switch {
	case errors.Is(err, storage.ErrSecretNotFound):
		return huma.Error404NotFound("secret not found")
	case errors.Is(err, storage.ErrComponentNotFound):
		return huma.Error404NotFound("component not found")
	case errors.Is(err, storage.ErrSecretForbidden):
		return huma.Error403Forbidden("forbidden")
	case errors.Is(err, storage.ErrSecretFromEnv):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, storage.ErrSecretInUse):
		return huma.Error409Conflict("a notification target signs with this secret; unbind it from the target first")
	case errors.Is(err, storage.ErrSecretExists):
		return huma.Error409Conflict("a secret with this name already exists at this scope")
	case errors.Is(err, storage.ErrUnknownSecretType):
		return huma.Error422UnprocessableEntity("unknown secret_type")
	case errors.Is(err, storage.ErrSecretOwnerNotFound):
		return huma.Error422UnprocessableEntity("secret owner not found")
	case errors.Is(err, storage.ErrEntityNameIsUUID):
		return huma.Error422UnprocessableEntity("secret name may not be a uuid")
	case errors.Is(err, storage.ErrInvalidEntityName):
		return huma.Error422UnprocessableEntity("secret name must be lowercase letters, digits, and hyphens, starting with a letter or digit")
	case errors.Is(err, storage.ErrSecretFieldInvalid):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, storage.ErrNoSecretProvider):
		return huma.Error500InternalServerError("no encryption key provider configured")
	default:
		return huma.Error500InternalServerError("secret operation failed")
	}
}

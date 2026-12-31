package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/driver"
	"github.com/jackc/pgx/v5"
)

// The secret an endpoint uses (#820, ADR-0820). A person picks it by name or by
// id. The endpoint keeps the id, so a second secret with the same name never
// changes what the endpoint uses. Only a secret that applies to the endpoint's
// component can be picked: its own, one of its parents', its location's, or the
// platform's. When several share the name, the nearest one is picked.

// secretPlace is where an endpoint stands when its secret is picked: its
// component, or the location a component not made yet will have. With neither,
// only a platform secret applies.
type secretPlace struct{ componentID, locationID string }

// placeOfComponent is the place of an endpoint on a component, or on none.
func placeOfComponent(id *string) secretPlace {
	if id == nil {
		return secretPlace{}
	}
	return secretPlace{componentID: *id}
}

// secretAsk is one secret looked up at one place: by its id or by its name.
type secretAsk struct {
	ref   string
	place secretPlace
}

// heldSecret is a secret as the bind checks need it: its row without the value,
// and its type's name. env is set for a secret the server's environment holds.
type heldSecret struct {
	secretRow
	env *envSecret
}

// envHeld is an env secret as a heldSecret.
func envHeld(e *envSecret) *heldSecret {
	return &heldSecret{env: e, secretRow: secretRow{
		id: envSecretIDPrefix + e.Name, name: e.Name, secretType: e.typ.Name, version: e.version,
		ownerKind: "platform", adminSensitive: e.typ.DefaultAdminSensitive,
	}}
}

// secretPlacesSQL opens both lookups below. For each ask ($1 the reference, $2
// the component, $3 the location, in step) it finds every owner whose secrets
// apply there, with the band and depth resolveSecretsSQL ranks by: a component
// before a location, and the nearest of each first. A system never has a
// secret that applies. The chains are walked once for all the asks. The CYCLE
// guards protect against a broken parent edge.
const secretPlacesSQL = `
with recursive
want(ord, ref, place, component_id, location_id) as (
    select k.ord - 1, k.ref, coalesce(nullif(k.comp, ''), nullif(k.loc, ''))::uuid, nullif(k.comp, '')::uuid, nullif(k.loc, '')::uuid
    from unnest($1::text[], $2::text[], $3::text[]) with ordinality as k(ref, comp, loc, ord)
),
places(place, component_id, location_id) as (
    select c.id, c.id, c.location_id from component c where c.id in (select component_id from want)
    union
    select w.location_id, null::uuid, w.location_id from want w where w.component_id is null and w.location_id is not null
),
comp_chain(place, id, depth) as (
    select place, component_id, 0 from places where component_id is not null
    union all
    select cc.place, c.parent_id, cc.depth + 1
    from component c join comp_chain cc on c.id = cc.id
    where c.parent_id is not null
) cycle place, id set comp_cyc using comp_path,
loc_chain(place, id, depth) as (
    select place, location_id, 0 from places where location_id is not null
    union all
    select lc.place, l.parent_id, lc.depth + 1
    from location l join loc_chain lc on l.id = lc.id
    where l.parent_id is not null
) cycle place, id set loc_cyc using loc_path,
owners(place, owner_kind, owner_id, band, depth) as (
    select place, 'location', id, 1, depth from loc_chain where not loc_cyc
    union all
    select place, 'component', id, 3, depth from comp_chain where not comp_cyc
)`

// applyingSecretsSQL returns, for each ask, the secrets that apply at its
// place, the nearest first. match joins a secret to the ask: by id or by name.
func applyingSecretsSQL(match string) string {
	return secretPlacesSQL + `
select w.ord, s.id::text, s.name, s.owner_kind,
    coalesce(s.component_id::text, s.system_id::text, s.location_id::text),
    s.admin_sensitive, s.value, st.name
from want w
join secret s on ` + match + `
join secret_type st on st.id = s.secret_type
left join owners o on o.place = w.place and o.owner_kind = s.owner_kind and o.owner_id = coalesce(s.component_id, s.location_id)
where s.owner_kind = 'platform' or o.place is not null
order by w.ord, coalesce(o.band, 0) desc, coalesce(o.depth, 0)`
}

var (
	applyingSecretsByIDSQL   = applyingSecretsSQL(`s.id = w.ref::uuid`)
	applyingSecretsByNameSQL = applyingSecretsSQL(`s.name = w.ref`)
)

// applyingSecrets runs one of the two lookups and returns the secrets found for
// each ask, in the order given, the nearest first.
func applyingSecrets(ctx context.Context, q querier, sql string, asks []secretAsk) ([][]secretRow, error) {
	refs, comps, locs := make([]string, len(asks)), make([]string, len(asks)), make([]string, len(asks))
	for i, a := range asks {
		refs[i], comps[i], locs[i] = a.ref, a.place.componentID, a.place.locationID
	}
	rows, err := q.Query(ctx, sql, refs, comps, locs)
	if err != nil {
		return nil, fmt.Errorf("storage: secrets that apply: %w", err)
	}
	defer rows.Close()
	out := make([][]secretRow, len(asks))
	for rows.Next() {
		var i int
		var r secretRow
		if err := rows.Scan(&i, &r.id, &r.name, &r.ownerKind, &r.ownerID, &r.adminSensitive, &r.value, &r.secretType); err != nil {
			return nil, fmt.Errorf("storage: scan a secret that applies: %w", err)
		}
		out[i] = append(out[i], r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: secrets that apply: %w", err)
	}
	return out, nil
}

// secretsFor is the one secret each reference means at its place, nil when none
// applies: the secret with that id, or the nearest with that name. A platform
// secret from the server's environment comes last, as the platform is the
// farthest owner. It runs at most two statements for the whole set.
func (p *PG) secretsFor(ctx context.Context, q querier, asks []secretAsk) ([]*heldSecret, error) {
	out := make([]*heldSecret, len(asks))
	var byID, byName []int // the asks looked up each way
	for i, a := range asks {
		switch name, env := strings.CutPrefix(a.ref, envSecretIDPrefix); {
		case env:
			if e := p.envSecretNamed(name); e != nil {
				out[i] = envHeld(e)
			}
		case isUUID(a.ref):
			byID = append(byID, i)
		default:
			byName = append(byName, i)
		}
	}
	for sql, at := range map[string][]int{applyingSecretsByIDSQL: byID, applyingSecretsByNameSQL: byName} {
		if len(at) == 0 {
			continue
		}
		part := make([]secretAsk, len(at))
		for k, i := range at {
			part[k] = asks[i]
		}
		found, err := applyingSecrets(ctx, q, sql, part)
		if err != nil {
			return nil, err
		}
		for k, i := range at {
			if len(found[k]) > 0 {
				out[i] = &heldSecret{secretRow: found[k][0]}
			} else if e := p.envSecretNamed(asks[i].ref); e != nil {
				out[i] = envHeld(e)
			}
		}
	}
	return out, nil
}

// secretRight is what a caller may do with one secret: see it (their read
// scope, and for an admin-sensitive one where they hold the admin tier) and bind it. A secret
// they may not see they may not bind.
type secretRight struct{ visible, bindable bool }

// secretRights is the caller's right over each of these secrets, by id. It runs
// at most two statements for each kind of owner, and two more for the owners of
// admin-sensitive secrets.
func (p *PG) secretRights(ctx context.Context, q querier, secrets []*heldSecret, use SecretUse) (map[string]secretRight, error) {
	out := map[string]secretRight{}
	owned := map[string][]*heldSecret{} // by the kind of owner
	for _, s := range secrets {
		switch {
		case s.ownerKind == "platform" && s.adminSensitive && !use.Admin.All:
		case s.ownerKind == "platform":
			out[s.id] = secretRight{visible: use.Read.All, bindable: use.Read.All && use.Bind.All}
		case s.ownerID != nil:
			owned[s.ownerKind] = append(owned[s.ownerKind], s)
		}
	}
	for kind, of := range owned {
		tbl, ok := scopeKindTable(kind)
		if !ok {
			continue
		}
		var owners, sealed []string // sealed own an admin-sensitive one
		for _, s := range of {
			owners = append(owners, *s.ownerID)
			if s.adminSensitive {
				sealed = append(sealed, *s.ownerID)
			}
		}
		owners, sealed = distinctIDs(owners), distinctIDs(sealed)
		read, err := inScopeTreeMany(ctx, q, tbl, owners, use.Read)
		if err != nil {
			return nil, err
		}
		bind, err := inScopeTreeMany(ctx, q, tbl, owners, use.Bind)
		if err != nil {
			return nil, err
		}
		adminSees, err := inScopeTreeMany(ctx, q, tbl, sealed, use.Admin.WithRoots())
		if err != nil {
			return nil, err
		}
		adminBinds := adminSees
		if len(use.Admin.ExcludeRootIDs) > 0 {
			if adminBinds, err = inScopeTreeMany(ctx, q, tbl, sealed, use.Admin); err != nil {
				return nil, err
			}
		}
		for _, s := range of {
			owner := *s.ownerID
			visible := read[owner] && (!s.adminSensitive || adminSees[owner])
			out[s.id] = secretRight{visible: visible, bindable: visible && bind[owner] && (!s.adminSensitive || adminBinds[owner])}
		}
	}
	return out, nil
}

// pickSecret turns the reference a person gave for a secret input into the id
// the endpoint keeps. The secret is found first (secretFor), and the caller's
// rights are checked on that one alone. A secret they may not see is refused in
// the words used for one that does not exist or does not apply, and no other
// secret is tried in its place.
func (p *PG) pickSecret(ctx context.Context, q querier, in driver.Input, ref string, place secretPlace, use SecretUse) (string, error) {
	found, err := p.secretsFor(ctx, q, []secretAsk{{ref, place}})
	if err != nil {
		return "", fmt.Errorf("storage: input %q: %w", in.Name, err)
	}
	if found[0] == nil {
		return "", pickedSecret(in, nil, secretRight{})
	}
	rights, err := p.secretRights(ctx, q, found, use)
	if err != nil {
		return "", fmt.Errorf("storage: scope the secret of input %q: %w", in.Name, err)
	}
	return found[0].id, pickedSecret(in, found[0], rights[found[0].id])
}

// pickedSecret judges the one secret found for an input, nil when none was.
func pickedSecret(in driver.Input, s *heldSecret, may secretRight) error {
	if s == nil || !may.visible {
		return fmt.Errorf("%w: input %q references a secret that does not exist or is not yours to use here; pick one owned by the component, one of its parents, its location or the platform", ErrAttachInvalid, in.Name)
	}
	return checkPicked(in, s, may.bindable)
}

// checkPicked checks a secret the caller can see: it is of the type the input
// needs, and the caller may bind it (secret:bind), since binding hands it to
// the target (#2047).
func checkPicked(in driver.Input, s *heldSecret, bindable bool) error {
	if s.secretType != in.SecretType {
		return fmt.Errorf("%w: input %q needs a %s secret, and %q is a %s", ErrAttachInvalid, in.Name, in.SecretType, s.name, s.secretType)
	}
	if !bindable {
		return fmt.Errorf("%w: input %q references secret %q, and handing a secret to a target takes the right to bind it (secret:bind)", ErrSecretForbidden, in.Name, s.name)
	}
	return nil
}

// pickPreviewSecret is pickSecret for a preview (#1163), which has no endpoint
// and so no component: the reference means a secret the caller can see. A name
// more than one of those has is refused, and the id picks one.
func (p *PG) pickPreviewSecret(ctx context.Context, q querier, in driver.Input, ref string, use SecretUse) (string, error) {
	match := `s.name = $1`
	if isUUID(ref) {
		match = `s.id = $1::uuid`
	}
	found, err := secretsWhere(ctx, q, match, ref)
	if err != nil {
		return "", err
	}
	if e := p.envSecretNamed(strings.TrimPrefix(ref, envSecretIDPrefix)); e != nil {
		found = append(found, envHeld(e))
	}
	rights, err := p.secretRights(ctx, q, found, use)
	if err != nil {
		return "", fmt.Errorf("storage: scope the secret of input %q: %w", in.Name, err)
	}
	seen := slices.DeleteFunc(found, func(s *heldSecret) bool { return !rights[s.id].visible })
	switch len(seen) {
	case 0:
		return "", fmt.Errorf("%w: input %q references a secret that does not exist or is not yours to use", ErrAttachInvalid, in.Name)
	case 1:
		return seen[0].id, checkPicked(in, seen[0], rights[seen[0].id].bindable)
	}
	return "", fmt.Errorf("%w: input %q references secret %q, which names more than one secret you can use; give the secret's id", ErrAttachInvalid, in.Name, ref)
}

// secretsWhere reads the secrets a condition over $1 matches, wherever they
// are, without their values. Every row is read before it returns, so a caller
// can check a scope on each in the same transaction (#3875).
func secretsWhere(ctx context.Context, q querier, match string, arg any) ([]*heldSecret, error) {
	rows, err := q.Query(ctx, `
		select s.id::text, s.name, s.owner_kind,
			coalesce(s.component_id::text, s.system_id::text, s.location_id::text),
			s.admin_sensitive, st.name
		from secret s join secret_type st on st.id = s.secret_type
		where `+match, arg)
	if err != nil {
		return nil, fmt.Errorf("storage: read secrets: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*heldSecret, error) {
		var s heldSecret
		return &s, r.Scan(&s.id, &s.name, &s.ownerKind, &s.ownerID, &s.adminSensitive, &s.secretType)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: read secrets: %w", err)
	}
	return out, nil
}

// isSecretID reports whether a stored secret input is an id. One written before
// endpoints kept the id holds a name, which is never looked up again: the
// secret must be picked again.
func isSecretID(ref string) bool {
	return isUUID(ref) || strings.HasPrefix(ref, envSecretIDPrefix)
}

// movedSecretChecks answers, for one placement write, whether the caller may
// bind a secret that an endpoint it moves already holds.
type movedSecretChecks struct {
	p      *PG
	use    SecretUse
	held   map[string]*heldSecret
	rights map[string]secretRight
}

// movedSecrets reads the secrets these ids name, and the caller's right over
// each, once for all the endpoints that hold them.
func (p *PG) movedSecrets(ctx context.Context, q querier, ids []string, use SecretUse) (*movedSecretChecks, error) {
	c := &movedSecretChecks{p: p, use: use, held: map[string]*heldSecret{}}
	stored := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !isUUID(id) })
	if len(stored) == 0 {
		return c, nil
	}
	found, err := secretsWhere(ctx, q, `s.id = any($1::uuid[])`, stored)
	if err != nil {
		return nil, err
	}
	for _, s := range found {
		c.held[s.id] = s
	}
	if c.rights, err = p.secretRights(ctx, q, found, use); err != nil {
		return nil, fmt.Errorf("storage: scope the moved secrets: %w", err)
	}
	return c, nil
}

// mayMove reports whether the caller may send the secret of this id to another
// collector, and the secret's name. It asks for the bind right whether or not
// the secret applies to the component now, because a component can move back. A
// deleted secret, and one still held by name, is never sent, so neither stops a
// move.
func (c *movedSecretChecks) mayMove(id string) (string, bool) {
	if name, ok := strings.CutPrefix(id, envSecretIDPrefix); ok {
		if e := c.p.envSecretNamed(name); e != nil {
			return name, envSecretVisible(e, c.use.Read, c.use.Admin) && c.use.Bind.All
		}
		// Not declared now, but it can be at the next start.
		return name, c.use.Read.All && c.use.Bind.All
	}
	s := c.held[id]
	if s == nil {
		return "", true
	}
	return s.name, c.rights[id].bindable
}

// The states of a secret an endpoint holds (EndpointSecret.State).
const (
	EndpointSecretReady       = "ready"          // it exists and applies to the component
	EndpointSecretDeleted     = "deleted"        // it was deleted
	EndpointSecretNotApplying = "does_not_apply" // the component moved away from its owner
	EndpointSecretPickAgain   = "pick_again"     // stored by name, before endpoints kept the id
)

// EndpointSecret is a secret an endpoint holds, as a read shows it: the input
// it fills, its name now (the stored name for pick_again, and empty for one
// that was deleted), and whether the endpoint can use it. ID is the secret's
// id, for the audit row; the API does not show it.
type EndpointSecret struct {
	Input string `json:"input"`
	Name  string `json:"name,omitempty"`
	State string `json:"state"`
	ID    string `json:"id,omitempty"`
}

// endpointSecretRefsSQL reads the secret inputs of the endpoints in $1, with
// the reference each holds. Each driver's spec is read once.
const endpointSecretRefsSQL = `
with eps as (
    select e.id, e.driver_id, e.component, e.inputs from endpoint e where e.id = any($1::uuid[]) and e.driver_id is not null
),
secret_input as materialized (
    select d.id as driver_id, i->>'name' as name
    from driver d cross join lateral jsonb_array_elements(case when jsonb_typeof(d.spec->'inputs') = 'array' then d.spec->'inputs' else '[]'::jsonb end) i
    where d.id in (select driver_id from eps) and i->>'kind' = 'secret'
)
select e.id::text, coalesce(e.component::text, ''), i.name, e.inputs->>i.name
from eps e join secret_input i on i.driver_id = e.driver_id
where coalesce(e.inputs->>i.name, '') <> ''
order by e.id, i.name`

// attachEndpointSecrets sets Secrets on each endpoint: every secret input it
// holds, with the secret's name and state. It runs at most three statements for
// the whole set.
func (p *PG) attachEndpointSecrets(ctx context.Context, q querier, its ...*Endpoint) error {
	byID := map[string]*Endpoint{}
	var ids []string
	for _, it := range its {
		it.Secrets = nil
		if it.DriverID != nil {
			byID[it.ID] = it
			ids = append(ids, it.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, endpointSecretRefsSQL, ids)
	if err != nil {
		return fmt.Errorf("storage: read endpoint secrets: %w", err)
	}
	type heldRef struct{ endpointID, componentID, input, ref string }
	refs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (heldRef, error) {
		var h heldRef
		return h, r.Scan(&h.endpointID, &h.componentID, &h.input, &h.ref)
	})
	if err != nil {
		return fmt.Errorf("storage: scan endpoint secrets: %w", err)
	}
	var stored []string
	for _, h := range refs {
		if isUUID(h.ref) {
			stored = append(stored, h.ref)
		}
	}
	held := map[string]*heldSecret{}
	applies := map[secretAsk]bool{}
	if len(stored) > 0 {
		found, err := secretsWhere(ctx, q, `s.id = any($1::uuid[])`, distinctIDs(stored))
		if err != nil {
			return err
		}
		for _, s := range found {
			held[s.id] = s
		}
		// A platform secret applies everywhere, so only the others are asked.
		var asks []secretAsk
		for _, h := range refs {
			ask := secretAsk{h.ref, secretPlace{componentID: h.componentID}}
			s := held[h.ref]
			if s == nil || applies[ask] {
				continue
			}
			if s.ownerKind == "platform" {
				applies[ask] = true
				continue
			}
			asks = append(asks, ask)
		}
		if len(asks) > 0 {
			got, err := applyingSecrets(ctx, q, applyingSecretsByIDSQL, asks)
			if err != nil {
				return err
			}
			for i, a := range asks {
				applies[a] = len(got[i]) > 0
			}
		}
	}
	for _, h := range refs {
		s := EndpointSecret{Input: h.input, State: EndpointSecretReady, ID: h.ref}
		switch name, env := strings.CutPrefix(h.ref, envSecretIDPrefix); {
		case env:
			s.Name = name
			if p.envSecretNamed(name) == nil {
				s.State = EndpointSecretDeleted
			}
		case !isUUID(h.ref):
			s.Name, s.State, s.ID = h.ref, EndpointSecretPickAgain, ""
		case held[h.ref] == nil:
			s.State = EndpointSecretDeleted
		default:
			s.Name = held[h.ref].name
			if !applies[secretAsk{h.ref, secretPlace{componentID: h.componentID}}] {
				s.State = EndpointSecretNotApplying
			}
		}
		byID[h.endpointID].Secrets = append(byID[h.endpointID].Secrets, s)
	}
	return nil
}

// ShownInputs is the endpoint's inputs as a person reads them: a secret input
// is the secret's name, and is left out when the endpoint cannot use the secret
// (Secrets says why).
func (it *Endpoint) ShownInputs() []byte {
	if len(it.Secrets) == 0 {
		return it.Inputs
	}
	var inputs map[string]any
	if err := json.Unmarshal(it.Inputs, &inputs); err != nil {
		return nil
	}
	for _, s := range it.Secrets {
		if s.State == EndpointSecretReady {
			inputs[s.Input] = s.Name
		} else {
			delete(inputs, s.Input)
		}
	}
	out, err := json.Marshal(inputs)
	if err != nil {
		return nil
	}
	return out
}

// auditImage is the endpoint as its audit row keeps it: the inputs as a person
// reads them, with the id of each secret beside its name in Secrets.
func (it *Endpoint) auditImage() *Endpoint {
	img := *it
	img.Inputs = it.ShownInputs()
	return &img
}

// keepSecrets works out the secret inputs of an edit. An input the edit leaves
// alone keeps the secret the endpoint holds, and so does one sent back as the
// name the endpoint shows. To move to another secret of that same name, the
// edit sends its id. A secret still held by name must be picked again.
func keepSecrets(before *Endpoint, inputs, patch map[string]string) error {
	for _, s := range before.Secrets {
		sent, edited := patch[s.Input]
		switch {
		case edited && s.State == EndpointSecretReady && sent == s.Name:
			inputs[s.Input] = s.ID
		case !edited && s.State == EndpointSecretPickAgain:
			if _, ok := inputs[s.Input]; ok {
				return fmt.Errorf("%w: input %q must have its secret picked again: this endpoint holds only the name %q", ErrEndpointPatchInvalid, s.Input, s.Name)
			}
		}
	}
	return nil
}

// EndpointSecretByName is one endpoint input that still holds a secret by name.
type EndpointSecretByName struct{ Endpoint, Input, Name string }

// StoredEndpointSecretsByName lists, for the boot audit, the endpoints that
// still hold a secret by name (ADR-0820). They collect nothing with it until
// the secret is picked again, so the server says so at start.
func (p *PG) StoredEndpointSecretsByName(ctx context.Context) ([]EndpointSecretByName, error) {
	rows, err := p.pool.Query(ctx, `
		select coalesce(c.name || '/', '') || e.name, i->>'name', e.inputs->>(i->>'name')
		from endpoint e join driver d on d.id = e.driver_id
		left join component c on c.id = e.component
		cross join lateral jsonb_array_elements(case when jsonb_typeof(d.spec->'inputs') = 'array' then d.spec->'inputs' else '[]'::jsonb end) i
		where i->>'kind' = 'secret' and coalesce(e.inputs->>(i->>'name'), '') <> ''
		order by 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("storage: audit the stored endpoint secrets: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (EndpointSecretByName, error) {
		var s EndpointSecretByName
		return s, r.Scan(&s.Endpoint, &s.Input, &s.Name)
	})
	if err != nil {
		return nil, fmt.Errorf("storage: audit the stored endpoint secrets: %w", err)
	}
	return slices.DeleteFunc(all, func(s EndpointSecretByName) bool { return isSecretID(s.Name) }), nil
}

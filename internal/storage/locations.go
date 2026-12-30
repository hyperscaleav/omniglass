package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/updatemask"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Location-layer sentinel errors. The API maps them to status: ErrLocationNotFound
// is the non-disclosing 404 (absent, or outside the caller's read scope, which are
// indistinguishable by design); ErrLocationForbidden is the 403 for a target the
// caller can read but not act on; the rest are request faults.
var (
	ErrLocationNotFound    = errors.New("storage: location not found")
	ErrLocationForbidden   = errors.New("storage: action not permitted on this location")
	ErrLocationOccupied    = errors.New("storage: location has child locations")
	ErrLocationExists      = errors.New("storage: location name already exists")
	ErrParentNotFound      = errors.New("storage: parent location not found")
	ErrUnknownType         = errors.New("storage: unknown location_type")
	ErrPlacementNotAllowed = errors.New("storage: placement not allowed for this location_type")
	ErrLocationCycle       = errors.New("storage: cannot move a location under itself or a descendant")
	ErrReservedTypeID      = errors.New("storage: \"root\" is a reserved location_type id")

	// ErrLocationTypeNoNameRule is asking the platform to name a location whose
	// location_type carries no name rule (#687): a nameless create, or
	// :resetName. It is a refusal by POLICY, not a gap, and it is what EVERY
	// shipped place type answers: a campus's, a building's, a floor's or a
	// room's name is ground truth an operator holds ("17c" is a fact, not a
	// default), so generating one would be the platform guessing. `floor` was
	// the one exception for two slices and ADR-0103 reversed it, because a
	// floor's designation (B2, LG, G, M, 12A) is not an integer and an ordinal
	// cannot spell it. Naming the missing fact beats a silent no-op, which would
	// report a reset that never happened.
	//
	// It refused unconditionally on this tier for one slice (#686 shipped the
	// pen and the verbs ahead of the generator, so a location an operator named
	// then is already frozen now), and in a SHIPPED fleet it refuses
	// unconditionally again. A rule reaches it only when an operator declares a
	// positional type of their own.
	//
	// The message names the WAY OUT, not only the missing fact, because the
	// path an operator meets it on most is neither of the two above:
	// RECLASSIFYING a platform-named location to a type with no rule (which is
	// every shipped one) lands here, and there "name it yourself" is advice with
	// nowhere to take it, since the patch that reclassifies carries no name
	// field. The system tier's twin (ErrSystemTypeRequiredForName) names its
	// escape for the same reason.
	ErrLocationTypeNoNameRule = errors.New("storage: this location_type has no name rule, so the platform cannot generate a name for it; supply a name on create, or :rename the location to claim its name before reclassifying it to this type")

	// ErrLocationExistsUnderParent / ErrLocationExistsAtRoot name which
	// placement bucket a 23505 collided in (#627 scopes name uniqueness to
	// placement: unique under a given parent, or unique among roots, but not
	// across both at once). Each wraps ErrLocationExists via %w, so
	// errors.Is(err, ErrLocationExists) still matches either generically.
	ErrLocationExistsUnderParent = fmt.Errorf("storage: a location with this name already exists under this parent: %w", ErrLocationExists)
	ErrLocationExistsAtRoot      = fmt.Errorf("storage: a root location with this name already exists: %w", ErrLocationExists)
)

// RootPlacement is the reserved allowed_parent_types member meaning "may sit at
// the top, no parent." It is not a real location_type id: CreateLocationType
// refuses it (ErrReservedTypeID), so a real type can never collide with the
// sentinel.
const RootPlacement = "root"

// PlacementError is a location placement violation: childType (a location_type
// id) may not be placed under a parent of ParentType (a location_type id, or
// "" for a root placement, no parent). It wraps ErrPlacementNotAllowed via
// Unwrap, so errors.Is still matches generically; errors.As extracts the two
// type names for the API's 422 message.
type PlacementError struct {
	ChildType  string
	ParentType string // "" for a rejected root placement
}

func (e *PlacementError) Error() string {
	if e.ParentType == "" {
		return fmt.Sprintf("%s is not allowed at root", e.ChildType)
	}
	return fmt.Sprintf("%s is not allowed under %s", e.ChildType, e.ParentType)
}

func (e *PlacementError) Unwrap() error { return ErrPlacementNotAllowed }

// validatePlacement enforces a location_type's allowed_parent_types against a
// candidate placement: parentType is the parent location's type, or nil for a
// root placement (no parent). An empty (or unset) allowed set is
// unconstrained. Three paths call this before writing: CreateLocation, the
// reparent in MoveLocation, and the reclassify-in-place in UpdateLocation (the
// final type against the current parent), so retyping cannot bypass what a move
// would refuse. A childType that does not exist in the catalog is
// left to the insert's FK check (ErrUnknownType), not this validator.
func (p *PG) validatePlacement(ctx context.Context, q querier, childType string, parentType *string) error {
	// Resolved over the operator's shadow, not read from the official row: an
	// operator who forked a shipped type to widen where it may sit is placing
	// locations by THEIR rule, and reading the shipped column here would
	// enforce a constraint they had already replaced.
	lt, err := scanLocationTypeResolved(q.QueryRow(ctx, locationTypeResolved+` where lt.id = (select r.id from `+refRows("location_type", childType)+` r where r.`+catalogRefCol(childType)+` = $1)`, childType))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: load allowed_parent_types for %q: %w", childType, err)
	}
	allowed := lt.AllowedParentTypes
	if len(allowed) == 0 {
		return nil
	}
	if parentType == nil {
		if slices.Contains(allowed, RootPlacement) {
			return nil
		}
		return &PlacementError{ChildType: childType}
	}
	if slices.Contains(allowed, *parentType) {
		return nil
	}
	return &PlacementError{ChildType: childType, ParentType: *parentType}
}

// locationIsDescendant reports whether candidateID is targetID or a descendant
// of it (self-inclusive): the cycle guard for a reparent, which must not move a
// location under itself or one of its own children.
func (p *PG) locationIsDescendant(ctx context.Context, q querier, targetID, candidateID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		with recursive sub(id) as (
			select id from location where id = $1
			union all
			select l.id from location l join sub on l.parent_id = sub.id
		) cycle id set is_cycle using path
		select exists(select 1 from sub where id = $2)`,
		targetID, candidateID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("storage: descendant check: %w", err)
	}
	return ok, nil
}

// Location is a place in the fleet tree: name-addressable (name is globally
// unique), classified by location_type, and nested under an optional parent.
type Location struct {
	ID    string
	Name  string
	Label string
	// NameGenerated is the NAME's pen (#686); see System's own field for the
	// polarity. True only when the row's location_type carried a name rule at
	// the moment the platform minted the name (#687). Every location that
	// predates that rule holds the pen, since :rename froze it false a slice
	// before the generator existed.
	NameGenerated bool
	// Ordinal is the number the generator allocated for this row's name (#687),
	// null for a name an operator typed or renamed; see System's own field. It
	// is the number itself, never the digits in the name: a positional
	// location's name IS its ordinal, and a stemmed one with a suppressed first
	// ordinal ("wing", ordinal 1) has no digits in its name at all.
	Ordinal *int
	// LabelGenerated is the label's pen (#682); see System's own field
	// for the polarity and what a write does with it.
	LabelGenerated bool
	LocationType   string
	LocationTypeID string
	ParentID       *string
	// The name the API addresses the parent by; ParentID above is internal.
	ParentName *string
	// Path, PathSegments, and Renders are the dotted address (no accessor: a
	// location's own address IS its location-tree ancestor chain) and its two
	// display-only compact forms (#627 Task 15), attached by
	// attachLocationPaths after every GET or LIST fetch; see Component's own
	// Path field for the full reasoning (write paths leave this zero-value).
	Path         string
	PathSegments []string
	Renders      Renders
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// LocationSpec is the create input. ParentName nil makes a root location, which
// only an all-scoped create grant may place.
//
// Name is optional (#687), exactly as a component's and a system's are: empty
// asks the platform to mint one from the location_type's name rule, and a type
// carrying no rule refuses (ErrLocationTypeNoNameRule) rather than inventing a
// name for a place whose real one an operator holds.
type LocationSpec struct {
	Name         string
	Label        string
	LocationType string
	ParentName   *string
	// ExpectedName is the create form's precondition (#702): the name the form
	// previewed and locked its name field on. Nil is no precondition. See
	// ComponentSpec.ExpectedName for why it is the name and not the ordinal, and
	// why it is still not the name field.
	ExpectedName *string
}

// LocationPatch is the update input: nil fields are left unchanged.
//
// There is deliberately no Name here. A rename is RenameLocation, its own act under
// its own permission, because it breaks the references an operator stored outside
// this system. There is deliberately no ParentName here either (#627 Task 13): a
// reparent is its own act, MoveLocation, gated by location:move rather than
// location:update; see that function's doc comment for why.
type LocationPatch struct {
	Label        *string
	LocationType *string
}

// LocationMove is the :move input: ParentName nil is a no-op (only a
// direct-gateway caller would pass one; the API requires it, since a location's
// :move carries no other field). A named parent re-parents the location (a tree
// move), cycle-guarded and placement-validated exactly like create. An explicit
// empty string is refused (ErrParentNotFound, a 404 since #1343): MoveLocation
// does NOT gain a clear-to-root capability locations have never had. UpdateLocation's old
// ParentName patch never had a "" branch either (it always resolved the parent
// unconditionally, so an empty string already 422'd before this split), so this
// is a straight carry of existing behavior into its own act, not a new
// restriction; see the ADR for why the asymmetry with component/system (which
// DO gain a guarded clear-to-root under :move) is deliberate rather than closed.
type LocationMove struct {
	ParentName *string
	// Secrets is as ComponentMove.Secrets (#3514).
	Secrets SecretUse
	// Match is the caller's update scopes: a move under a service's location
	// gives it more to match (guardMatchedMove, #3760).
	Match MatchUse
}

// LocationType is a catalog row classifying a location: a stable id, the
// official flag, a label, an icon (a glyph key the console renders as
// the leading glyph on every location of this type), and AllowedParentTypes,
// the placement constraint: a set of location_type ids and/or RootPlacement
// this type may be placed under. An empty set is unconstrained. It is the
// only shape-definer for a location, which has no template. The catalog
// lists alphabetically by label; there is no ordering field.
type LocationType struct {
	// ID is the uuid primary key, Name the renameable slug handle (ADR-0062). The
	// allowed_parent_types array still holds slugs, a within-catalog reference by
	// name that this epic leaves as-is.
	ID                 string
	Name               string
	Official           bool
	Label              string
	Icon               string
	AllowedParentTypes []string
	// LabelRule is this type's label rule (#682), nullable: null defers to
	// the global tier. A location_type is flat (no parent link), so there is
	// nothing to inherit from and the two tiers are the whole ladder.
	LabelRule *string
	// NameRule is this type's opt-in to GENERATING the names of the locations
	// it classifies (#687), nullable: null means an operator names every one of
	// them, which is where all four shipped types stay (ADR-0103). Unlike
	// LabelRule it is a declaration rather than a rule string, and unlike
	// LabelRule it has no tier above it to defer to: a name either comes from
	// this rule or from the operator (ADR-0102).
	NameRule *NameRule
	// Forked is derived at read time from the presence of a catalog_shadow
	// row, never stored on the catalog itself (#703, ADR-0095). Official alone
	// is "shipped", neither is "yours", both together is "yours, overriding
	// shipped".
	Forked bool
}

// locationTypeCatalog is this catalog's key in catalog_shadow. The second
// adopter of the fork primitive (catalogshadow.go), after component_type.
const locationTypeCatalog = "location_type"

// locationTypeResolved selects a location_type together with its operator
// shadow, the read every caller outside the seed goes through. The join is a
// left join on the row's own uuid, so an unforked row reads exactly as before
// and a forked one carries the image scanLocationTypeResolved overlays.
const locationTypeResolved = `
	select lt.id, lt.name, lt.official, coalesce(lt.label, ''), lt.icon, lt.allowed_parent_types, lt.label_rule, lt.name_rule, s.image
	from location_type lt
	left join catalog_shadow s on s.catalog = '` + locationTypeCatalog + `' and s.row_id = lt.id`

// UpsertLocationType installs or updates a location type by name, the boot-seed
// phase's write and the authoritative one: ON CONFLICT DO UPDATE, so a value a
// release WITHDRAWS (a rule removed from location_types.yaml) is actually gone
// from a fleet that already seeded it, rather than frozen at whatever the
// first boot wrote (#703).
//
// It stomps nothing an operator owns, because an operator does not own these
// rows any more: a shipped location type seeds official=true and their edit of
// one is a fork in catalog_shadow, resolved OVER this row on every read
// (ADR-0095). The insert-if-absent it replaced was the other half of the same
// bargain, and it is what made a withdrawal unreachable.
func (p *PG) UpsertLocationType(ctx context.Context, lt LocationType) error {
	rule, err := nameRuleJSON(lt.NameRule)
	if err != nil {
		return fmt.Errorf("storage: upsert location_type %q: %w", lt.Name, err)
	}
	if _, err := p.pool.Exec(ctx, `
		insert into location_type (namespace, name, official, label, icon, allowed_parent_types, label_rule, name_rule)
		values (case when $2 then 'builtin' else 'local' end, $1, $2, $3, $4, $5, $6, $7)
		on conflict (namespace, name) do update
			set official             = excluded.official,
			    label         = excluded.label,
			    icon                 = excluded.icon,
			    allowed_parent_types = excluded.allowed_parent_types,
			    label_rule           = excluded.label_rule,
			    name_rule            = excluded.name_rule`,
		lt.Name, lt.Official, labelOrNull(lt.Label), lt.Icon, normalizeAllowedParentTypes(lt.AllowedParentTypes), nilIfEmpty(lt.LabelRule), rule); err != nil {
		return fmt.Errorf("storage: upsert location_type %q: %w", lt.Name, err)
	}
	return nil
}

// nameRuleJSON encodes a name rule for its jsonb column, refusing one that
// cannot mint a legal name BEFORE it is stored (ErrInvalidNameRule, a 422).
// Every write path funnels through it, the boot seed included, so a shipped
// rule is held to the same bar an operator's is: a stored rule that cannot mint
// would surface as a failed create on a path that supplied nothing wrong.
//
// nil is no rule, written as SQL null: the opt-out, and the one spelling of it.
func nameRuleJSON(r *NameRule) (any, error) {
	if r == nil {
		return nil, nil
	}
	if err := validateNameRule(r); err != nil {
		return nil, err
	}
	b, err := json.Marshal(r.normalized())
	if err != nil {
		return nil, fmt.Errorf("storage: encode name rule: %w", err)
	}
	return b, nil
}

// normalizeAllowedParentTypes returns a non-nil slice so a nil set writes and
// reads back as an empty text[], not SQL null (the column is not null, and
// "empty" is a meaningful, first-class state: unconstrained).
func normalizeAllowedParentTypes(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ListLocationTypes returns every location type, ordered alphabetically by
// label then name, each row resolved over its operator shadow. A forked
// row is one row here, not two: the shadow is an overlay on the row it names,
// never a second entry in the catalog.
//
// The ORDER BY reads the resolved label (the shadow's when there is one)
// so a relabelling fork sorts where an operator expects it, and it stays in SQL
// so the collation the catalog has always ordered by is the one it still
// orders by.
//
// The ORDER BY resolves the shadow on the PRESENCE of the key rather than with a
// coalesce, for the reason ListComponentTypes gives: a fork that cleared its
// label holds the key as JSON null, and a coalesce would sort it under the
// official label rather than at the end (#613).
func (p *PG) ListLocationTypes(ctx context.Context) ([]LocationType, error) {
	rows, err := p.pool.Query(ctx, locationTypeResolved+`
		order by case when s.image ? 'label' then s.image->>'label' else lt.label end nulls last, lt.name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list location_types: %w", err)
	}
	defer rows.Close()
	var out []LocationType
	for rows.Next() {
		lt, err := scanLocationTypeResolved(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan location_type: %w", err)
		}
		out = append(out, *lt)
	}
	return out, rows.Err()
}

// GetLocationType resolves one location type by name or uuid over its operator
// shadow. An unknown ref is ErrTypeNotFound.
//
// Both ref forms address the same logical row whether it is forked or not: the
// shadow shares the official row's uuid and never touches its name, so the
// namespace is not part of the address and never reaches a caller (ADR-0095
// decision 1).
func (p *PG) GetLocationType(ctx context.Context, ref string) (*LocationType, error) {
	lt, err := scanLocationTypeResolved(p.pool.QueryRow(ctx, locationTypeResolved+` where lt.id = (select r.id from `+refRows("location_type", ref)+` r where r.`+catalogRefCol(ref)+` = $1)`, ref))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTypeNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get location_type %q: %w", ref, err)
	}
	return lt, nil
}

// locationTypeCols is the column list every location_type read scans, in struct
// order, and scanLocationType is the one decode of it. They exist because
// name_rule arrived as the second column needing more than a straight scan (the
// first being allowed_parent_types' nil-to-empty normalization), and two call
// sites decoding jsonb by hand is how a list and a write path start disagreeing
// about what an absent rule reads as.
const locationTypeCols = `id, name, official, coalesce(label, ''), icon, allowed_parent_types, label_rule, name_rule`

func scanLocationType(row pgx.Row) (*LocationType, error) {
	var lt LocationType
	var rule []byte
	if err := row.Scan(&lt.ID, &lt.Name, &lt.Official, &lt.Label, &lt.Icon, &lt.AllowedParentTypes, &lt.LabelRule, &rule); err != nil {
		return nil, err
	}
	lt.AllowedParentTypes = normalizeAllowedParentTypes(lt.AllowedParentTypes)
	if len(rule) > 0 {
		var r NameRule
		if err := json.Unmarshal(rule, &r); err != nil {
			return nil, fmt.Errorf("decode name rule: %w", err)
		}
		r = r.normalized()
		lt.NameRule = &r
	}
	return &lt, nil
}

// scanLocationTypeResolved scans a locationTypeResolved row and applies the
// operator's shadow over the official values, so no caller above the gateway
// ever sees which of the two it got.
func scanLocationTypeResolved(row pgx.Row) (*LocationType, error) {
	var lt LocationType
	var rule, image []byte
	if err := row.Scan(&lt.ID, &lt.Name, &lt.Official, &lt.Label, &lt.Icon, &lt.AllowedParentTypes, &lt.LabelRule, &rule, &image); err != nil {
		return nil, err
	}
	lt.AllowedParentTypes = normalizeAllowedParentTypes(lt.AllowedParentTypes)
	if len(rule) > 0 {
		var r NameRule
		if err := json.Unmarshal(rule, &r); err != nil {
			return nil, fmt.Errorf("decode name rule: %w", err)
		}
		r = r.normalized()
		lt.NameRule = &r
	}
	resolved, err := applyLocationTypeImage(lt, image)
	if err != nil {
		return nil, err
	}
	resolved.Forked = len(image) > 0
	return &resolved, nil
}

// locationTypeShadowImage is the mutable-column projection a fork captures: the
// whole set, every time (ADR-0095 decision 2), each nullable column written as
// an explicit null rather than dropped, so a rule an operator CLEARED reads
// back cleared instead of re-adopting the shipped one on the next read.
//
// It deliberately omits id, name and official. Those are structure, and
// structure is official space: a shadow restates a row's facts, it never
// renames the row or changes where it came from. This catalog has no parent
// link to omit, being flat.
func locationTypeShadowImage(lt LocationType) ([]byte, error) {
	var rule *NameRule
	if lt.NameRule != nil {
		n := lt.NameRule.normalized()
		rule = &n
	}
	image, err := json.Marshal(map[string]any{
		"label":                labelOrNull(lt.Label),
		"icon":                 lt.Icon,
		"allowed_parent_types": normalizeAllowedParentTypes(lt.AllowedParentTypes),
		"label_rule":           lt.LabelRule,
		"name_rule":            rule,
	})
	if err != nil {
		return nil, fmt.Errorf("storage: marshal location_type shadow: %w", err)
	}
	return image, nil
}

// applyLocationTypeImage overlays a shadow image onto the official row. An
// empty image is the unforked case and returns the row untouched; a key the
// image does not carry (a column added to the catalog after the fork was
// taken) falls back to the official value; a key it carries as null clears the
// column, which on name_rule means "an operator names these locations" and is
// the answer #692 exists to make reachable, not an absence.
func applyLocationTypeImage(lt LocationType, image []byte) (LocationType, error) {
	fields, err := shadowFields(image)
	if err != nil {
		return lt, err
	}
	if fields == nil {
		return lt, nil
	}
	if v, ok, err := shadowValue[string](fields, "label"); err != nil {
		return lt, err
	} else if ok {
		lt.Label = v
	}
	if v, ok, err := shadowValue[string](fields, "icon"); err != nil {
		return lt, err
	} else if ok {
		lt.Icon = v
	}
	if v, ok, err := shadowValue[[]string](fields, "allowed_parent_types"); err != nil {
		return lt, err
	} else if ok {
		lt.AllowedParentTypes = normalizeAllowedParentTypes(v)
	}
	if v, ok, err := shadowValue[*string](fields, "label_rule"); err != nil {
		return lt, err
	} else if ok {
		lt.LabelRule = v
	}
	if v, ok, err := shadowValue[*NameRule](fields, "name_rule"); err != nil {
		return lt, err
	} else if ok {
		if v != nil {
			n := v.normalized()
			v = &n
		}
		lt.NameRule = v
	}
	return lt, nil
}

// The location_type fields a PATCH can write, spelled as the wire body spells
// them, because an update_mask names wire fields (ADR-0091).
const (
	LocationTypeFieldLabel              = "label"
	LocationTypeFieldIcon               = "icon"
	LocationTypeFieldAllowedParentTypes = "allowed_parent_types"
	LocationTypeFieldLabelRule          = "label_rule"
	LocationTypeFieldNameRule           = "name_rule"
)

// LocationTypePatchFields is every field a location_type PATCH lets a write
// set, in the order a refusal lists them.
var LocationTypePatchFields = []string{
	LocationTypeFieldLabel, LocationTypeFieldIcon, LocationTypeFieldAllowedParentTypes,
	LocationTypeFieldLabelRule, LocationTypeFieldNameRule,
}

// LocationTypePatch carries the mutable fields of a location_type update; a nil
// field is left unchanged. AllowedParentTypes is a pointer to a slice so a
// caller can distinguish "leave unchanged" (nil) from "replace with this set"
// (a non-nil slice, including an empty one, which clears it back to
// unconstrained).
type LocationTypePatch struct {
	Label              *string
	Icon               *string
	AllowedParentTypes *[]string
	LabelRule          *string
	// NameRule sets the type's name rule. Under the IMPLIED mask (Write nil, a
	// caller that sends no update_mask) nil still leaves it alone, which is
	// what every caller predating #692 gets. Naming name_rule in the mask is
	// what writes it regardless, so mask + nil is the CLEAR: back to
	// operator-named, the state ADR-0102 calls the opt-out.
	NameRule *NameRule
	// Write is the resolved update_mask (#692, ADR-0091): the fields this write
	// writes. NIL means the caller sent no mask, read as the implied mask of
	// the fields the patch populated (a non-nil pointer). A NON-NIL empty set
	// is a caller naming no fields, and writes nothing.
	Write updatemask.Fields
}

// Populated is the patch's implied mask: the fields it carries a value for,
// AIP-134's reading of an absent update_mask. Every field here is a pointer, so
// "populated" is exactly "the caller set this pointer", which makes the implied
// mask byte-identical to the coalesce-per-field behavior this patch had before
// it carried a mask at all.
//
// Exported because the API resolves the wire mask against the same patch it is
// about to write, so "populated" is defined once for both layers rather than
// once per layer, where the two definitions would drift.
func (p LocationTypePatch) Populated() updatemask.Fields {
	f := updatemask.Fields{}
	set := func(name string, on bool) {
		if on {
			f[name] = true
		}
	}
	set(LocationTypeFieldLabel, p.Label != nil)
	set(LocationTypeFieldIcon, p.Icon != nil)
	set(LocationTypeFieldAllowedParentTypes, p.AllowedParentTypes != nil)
	set(LocationTypeFieldLabelRule, p.LabelRule != nil)
	set(LocationTypeFieldNameRule, p.NameRule != nil)
	return f
}

// writeFields is the write set this patch actually writes: the explicit mask
// when the caller resolved one, otherwise the implied mask over what it
// populated.
func (p LocationTypePatch) writeFields() updatemask.Fields {
	if p.Write != nil {
		return p.Write
	}
	return updatemask.Implied(p.Populated())
}

// applyLocationTypePatch is the whole of what a patch MEANS, as a pure function
// over the row an operator currently reads: no I/O, no transaction, no branch
// on whether the row is shipped. The two write paths differ only in where the
// result lands (the row itself, or a shadow of it), which is what keeps a fork
// and a direct write from drifting into two definitions of the same edit.
//
// A field outside the write set keeps what the row already had. A field inside
// it takes the patch's value, INCLUDING the zero value: that is the capability
// the implied mask cannot express, and for name_rule it is the only way back to
// operator-named (#692).
func applyLocationTypePatch(lt LocationType, patch LocationTypePatch) LocationType {
	w := patch.writeFields()
	if w.Has(LocationTypeFieldLabel) {
		lt.Label = derefStrOr(patch.Label, "")
	}
	if w.Has(LocationTypeFieldIcon) {
		lt.Icon = derefStrOr(patch.Icon, "")
	}
	if w.Has(LocationTypeFieldAllowedParentTypes) {
		var set []string
		if patch.AllowedParentTypes != nil {
			set = *patch.AllowedParentTypes
		}
		lt.AllowedParentTypes = normalizeAllowedParentTypes(set)
	}
	if w.Has(LocationTypeFieldLabelRule) {
		// nilIfEmpty keeps the house's three-state string sentinel working
		// alongside the mask: "" clears, as it always did, and the mask reaches
		// the same state without a value. ADR-0091 keeps both spellings.
		lt.LabelRule = nilIfEmpty(patch.LabelRule)
	}
	if w.Has(LocationTypeFieldNameRule) {
		lt.NameRule = patch.NameRule
	}
	return lt
}

// derefStrOr reads a string pointer with an explicit fallback, for the masked
// write where "named but absent" means the zero value rather than "unchanged".
func derefStrOr(s *string, fallback string) string {
	if s == nil {
		return fallback
	}
	return *s
}

// CreateLocationType inserts a custom (official=false) location_type and audits
// it. A duplicate id (including a seed-owned official id) is ErrTypeExists;
// "root" (the allowed_parent_types sentinel) is ErrReservedTypeID.
func (p *PG) CreateLocationType(ctx context.Context, actorID string, lt LocationType) (*LocationType, error) {
	if lt.Name == RootPlacement {
		return nil, ErrReservedTypeID
	}
	if err := ValidateName("location_type", lt.Name); err != nil {
		return nil, err
	}
	if err := validateLabelRule(lt.LabelRule); err != nil {
		return nil, err
	}
	lt.Official = false
	lt.AllowedParentTypes = normalizeAllowedParentTypes(lt.AllowedParentTypes)
	lt.LabelRule = nilIfEmpty(lt.LabelRule)
	// Refused here, at rule-EDIT time, which is the whole point of a rule that
	// is a declaration: a rule that cannot mint a legal name never reaches a
	// column some later create would have executed it from (ADR-0102).
	rule, err := nameRuleJSON(lt.NameRule)
	if err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create location_type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Scanned rather than Exec'd, which this insert's own `returning id` always
	// meant to do and never did: the id is minted by the database, so a caller
	// that discarded it handed the operator back a row with an EMPTY id (the
	// field the wire schema calls the stable handle that survives a rename) and
	// wrote an audit row keyed on the empty string, which commits because
	// resource_id is text. The static audit-key guard could not see it, since it
	// reads the expression at the call site and `lt.ID` is exactly the shape it
	// wants. CreateComponentType has always scanned its own RETURNING; this is
	// the same statement finally doing so, and it is also what makes the
	// normalized name_rule come back from the column rather than from the input.
	created, err := scanLocationType(tx.QueryRow(ctx,
		`insert into location_type (name, official, label, icon, allowed_parent_types, label_rule, name_rule)
		 values ($1, false, $2, $3, $4, $5, $6)
		 returning `+locationTypeCols,
		lt.Name, labelOrNull(lt.Label), lt.Icon, lt.AllowedParentTypes, lt.LabelRule, rule))
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrTypeExists
		}
		return nil, fmt.Errorf("storage: insert location_type %q: %w", lt.Name, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "location_type", created.ID, nil, created); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create location_type: %w", err)
	}
	return created, nil
}

// UpdateLocationType patches a location_type's label, icon,
// allowed_parent_types, label_rule or name_rule and audits it. An unknown ref
// is ErrTypeNotFound.
//
// An operator's own row is written in place, as it always was. A SHIPPED
// (official) row is never written: the patch FORKS it (#703, ADR-0095),
// storing the operator's whole version of the row as a shadow that every read
// resolves over the official one. The official row is byte-identical
// afterwards, so the next release can withdraw or improve what it ships, and
// RestoreLocationType discards the shadow to take those changes.
//
// Which fields the patch writes is the resolved update_mask's business
// (LocationTypePatch.Write): an absent mask writes the fields the patch
// populated, which is exactly what the coalesce-per-column statement this
// replaced did, and a mask naming name_rule with no rule CLEARS it (#692).
func (p *PG) UpdateLocationType(ctx context.Context, actorID, ref string, patch LocationTypePatch) (*LocationType, error) {
	if err := validateLabelRule(patch.LabelRule); err != nil {
		return nil, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update location_type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The catalog row is locked in its OWN statement, before the read that
	// resolves the shadow over it. The patch is applied in Go over the row that
	// read returned, so without the lock two concurrent patches of different
	// fields could each write a whole row computed from the same starting point
	// and the second would silently undo the first. The column-by-column
	// coalesce this replaced was immune by construction; the lock is what buys
	// that back.
	//
	// It was `for update of lt` on this read until #709: that is one statement,
	// so its snapshot predates the wait and the shadow it resolved was stale,
	// which serialised the two transactions without making the second read what
	// the first wrote. See lockCatalogRow for why the separate statement is
	// what closes it.
	if err := lockCatalogRow(ctx, tx, "location_type", ref); err != nil {
		return nil, err
	}
	current, err := scanLocationTypeResolved(tx.QueryRow(ctx, locationTypeResolved+` where lt.id = (select r.id from `+refRows("location_type", ref)+` r where r.`+catalogRefCol(ref)+` = $1)`, ref))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, fmt.Errorf("storage: load location_type %q: %w", ref, err)
	}
	updated := applyLocationTypePatch(*current, patch)
	// Refused here, at rule-EDIT time, which is the whole point of a rule that
	// is a declaration: a rule that cannot mint a legal name never reaches a
	// column some later create would have executed it from (ADR-0102). The
	// RESOLVED rule is encoded, not the patch's, so a fork and a direct write
	// hold the same value to the same bar.
	rule, err := nameRuleJSON(updated.NameRule)
	if err != nil {
		return nil, err
	}
	if current.Official {
		return p.forkLocationType(ctx, tx, actorID, *current, updated)
	}

	before, err := catalogAuditImage(ctx, tx, "location_type", current.ID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, fmt.Errorf("storage: audit image location_type %q: %w", ref, err)
	}
	lt, err := scanLocationType(tx.QueryRow(ctx, `
		update location_type set
			label         = $2,
			icon                 = $3,
			allowed_parent_types = $4,
			label_rule           = $5,
			name_rule            = $6::jsonb
		where id = $1
		returning `+locationTypeCols,
		current.ID, labelOrNull(updated.Label), updated.Icon, updated.AllowedParentTypes, updated.LabelRule, rule))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, fmt.Errorf("storage: update location_type %q: %w", ref, err)
	}
	after, err := catalogAuditImage(ctx, tx, "location_type", current.ID)
	if err != nil {
		return nil, fmt.Errorf("storage: audit image location_type %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "location_type", lt.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update location_type: %w", err)
	}
	return lt, nil
}

// forkLocationType is UpdateLocationType's shipped-row leg: it stores the row
// as the operator now reads it (their earlier fork, patched) as a shadow and
// leaves the official row untouched. Commits the caller's transaction.
//
// The audit records the operator's version before and after, keyed on the
// shipped row's uuid, because that uuid is the only address this row has ever
// had. A first fork has no "before" shadow, so it records the shipped values it
// forked from: the diff an operator wants is "what changed about this row".
func (p *PG) forkLocationType(ctx context.Context, tx pgx.Tx, actorID string, current, updated LocationType) (*LocationType, error) {
	before, err := locationTypeShadowImage(current)
	if err != nil {
		return nil, err
	}
	after, err := locationTypeShadowImage(updated)
	if err != nil {
		return nil, err
	}
	rowID, err := shadowRowID(current.ID)
	if err != nil {
		return nil, err
	}
	if err := putShadowImage(ctx, tx, locationTypeCatalog, rowID, after); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", locationTypeCatalog, current.ID,
		json.RawMessage(before), json.RawMessage(after)); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit fork location_type: %w", err)
	}
	updated.Forked = true
	return &updated, nil
}

// RestoreLocationType is restore-to-defaults: it deletes the operator's shadow
// so reads return the shipped row again, including whatever a later release has
// changed or WITHDRAWN about it. ErrTypeNotForked when the row carries no
// shadow (there is nothing to undo, and saying so beats a silent success);
// ErrTypeNotFound when the ref names nothing.
//
// This is the only delete an operator can aim at a shipped row, and it does not
// touch it: DeleteLocationType still refuses an official row, forked or not.
// Restoring an operator's OWN row is meaningless (there are no defaults behind
// it) and is ErrTypeNotForked too.
func (p *PG) RestoreLocationType(ctx context.Context, actorID, ref string) (*LocationType, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin restore location_type: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Locked before the resolved read, the same rule the patch path follows: a
	// restore that read a stale shadow would report ErrTypeNotForked for a fork
	// a concurrent edit had just taken, or audit an image that was already
	// replaced (#709).
	if err := lockCatalogRow(ctx, tx, "location_type", ref); err != nil {
		return nil, err
	}
	current, err := scanLocationTypeResolved(tx.QueryRow(ctx, locationTypeResolved+` where lt.id = (select r.id from `+refRows("location_type", ref)+` r where r.`+catalogRefCol(ref)+` = $1)`, ref))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTypeNotFound
		}
		return nil, fmt.Errorf("storage: load location_type %q: %w", ref, err)
	}
	if !current.Forked {
		return nil, ErrTypeNotForked
	}
	before, err := locationTypeShadowImage(*current)
	if err != nil {
		return nil, err
	}
	rowID, err := shadowRowID(current.ID)
	if err != nil {
		return nil, err
	}
	dropped, err := dropShadowImage(ctx, tx, locationTypeCatalog, rowID)
	if err != nil {
		return nil, err
	}
	if !dropped {
		return nil, ErrTypeNotForked
	}
	shipped, err := scanLocationTypeResolved(tx.QueryRow(ctx, locationTypeResolved+` where lt.id = $1`, current.ID))
	if err != nil {
		return nil, fmt.Errorf("storage: reload location_type %q: %w", ref, err)
	}
	if err := writeAuditRes(ctx, tx, actorID, "restore", locationTypeCatalog, current.ID,
		json.RawMessage(before), nil); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit restore location_type: %w", err)
	}
	return shipped, nil
}

// DeleteLocationType removes a custom location_type, refusing an official row and
// a row still referenced by a location.
func (p *PG) DeleteLocationType(ctx context.Context, actorID, id string) error {
	return deleteTypeRow(ctx, p, "location_type", "location_type", actorID, id, typeRef{table: "location", col: "location_type"})
}

// locationCols is the column list every location read scans, in struct order.
const locationCols = `id, name, coalesce(label, ''), name_generated, ordinal, label_generated,
	(select t.name from location_type t where t.id = location.location_type) as location_type, location.location_type as location_type_id, parent_id,
	(select p.name from location p where p.id = location.parent_id) as parent_name,
	created_at, updated_at`

func scanLocation(row pgx.Row) (*Location, error) {
	var l Location
	if err := row.Scan(&l.ID, &l.Name, &l.Label, &l.NameGenerated, &l.Ordinal, &l.LabelGenerated, &l.LocationType, &l.LocationTypeID, &l.ParentID, &l.ParentName,
		&l.CreatedAt, &l.UpdatedAt); err != nil {
		return nil, err
	}
	return &l, nil
}

// attachLocationPaths fills every l's Path/.PathSegments/.Renders (#627 Task
// 15), in one batch walk however long the page (#643, and one query rather
// than the accessor planes' three: a location's address is its own ancestor
// chain, with no plane root to cross to). A location has no accessor and no
// type-level abbreviation: location_type carries no abbrev column the way
// component_type does, so RenderBare gets nil and "" here and substitutes
// nothing. It now HAS an ordinal to pass (#687), and it is deliberately not
// passed: the render substitutes when it is given an abbrev and an ordinal
// together, so without the abbrev half there is nothing to compact, and a
// positional location's name already IS its ordinal. That is the same ruling
// ADR-0101 records for a system's bare render, reached for a different reason.
// full is unused
// (see attachSystemPaths' own doc comment for why the parameter exists
// anyway).
func attachLocationPaths(ctx context.Context, q querier, ls []*Location, full bool) error {
	_ = full
	if len(ls) == 0 {
		return nil
	}
	ids := make([]string, 0, len(ls))
	for _, l := range ls {
		ids = append(ids, l.ID)
	}
	paths, err := PathsOf(ctx, q, locationTable, ids)
	if err != nil {
		return err
	}
	for _, l := range ls {
		segs := paths[l.ID]
		l.PathSegments = segs
		l.Path = strings.Join(segs, ".")
		l.Renders = Renders{Dash: RenderDash(segs), Bare: RenderBare(segs, nil, "")}
	}
	return nil
}

// locationConfig drives the generic scoped-CRUD helpers for the location tree.
var locationConfig = scopedConfig[Location]{
	table: locationTable, cols: locationCols, resource: "location",
	scan: scanLocation, idOf: func(l *Location) string { return l.ID },
	notFound: ErrLocationNotFound, forbidden: ErrLocationForbidden, occupied: ErrLocationOccupied,
	attachPaths: attachLocationPaths,
}

// ListLocations returns the locations in the caller's read scope, ordered by
// name (the shared scoped-tree read path).
func (p *PG) ListLocations(ctx context.Context, read scope.Set) ([]Location, error) {
	return scopedList(ctx, p, locationConfig, read)
}

// GetLocation resolves a location by name within the caller's read scope; absent
// or out of scope is the same non-disclosing ErrLocationNotFound.
func (p *PG) GetLocation(ctx context.Context, name string, read scope.Set) (*Location, error) {
	return scopedGet(ctx, p, locationConfig, name, read)
}

// CreateLocation inserts a location under an optional parent and writes the audit
// row in the same transaction. A root location (no parent) requires an all create
// scope; a child requires the parent to be within the create scope, and a parent
// outside the read scope is the same ErrParentNotFound as one that does not
// exist (resolveCreateParent). The new
// row's owner is itself, so create scope is evaluated on the parent's placement.
// The child type's allowed_parent_types is enforced against the resolved parent
// (or root) before the insert.
func (p *PG) CreateLocation(ctx context.Context, actorID string, spec LocationSpec, read, create scope.Set) (*Location, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin create location: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	l, err := p.createLocationTx(ctx, tx, actorID, spec, read, create)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit create location: %w", err)
	}
	return l, nil
}

// resolveCreateParent resolves a location create's or move's parent reference
// by the three-way split (#1343, resolveCreateParentRef): inside write, the
// parent; readable but outside write, ErrLocationForbidden (403); unreadable or
// nowhere at all, ErrParentNotFound (404), one answer for both, so a
// location:create or location:move holder cannot probe location names it
// cannot read. This is what POST /locations:instantiate answers for its target
// location, and what the :renderLabel draft answers for the same parent.
func resolveCreateParent(ctx context.Context, q querier, ref string, read, write scope.Set) (*Location, error) {
	parent, err := resolveCreateParentRef(ctx, q, locationConfig, ref, "location", read, write)
	if errors.Is(err, ErrLocationNotFound) {
		return nil, ErrParentNotFound
	}
	return parent, err
}

// createLocationTx is CreateLocation inside the caller's transaction: the
// one create a location route and a planned subtree (CreatePlan) share.
func (p *PG) createLocationTx(ctx context.Context, tx pgx.Tx, actorID string, spec LocationSpec, read, create scope.Set) (*Location, error) {
	// An operator-typed name is validated now, before any other resolve, so a
	// bad slug fails fast (the existing behavior). A generated one is validated
	// too, but later, inside generateName, the one place every generation site
	// funnels through: it is not knowable until the type and the parent below
	// resolve. See CreateSystem's own comment on the same split.
	if spec.Name != "" {
		if err := ValidateName("location", spec.Name); err != nil {
			return nil, err
		}
	}

	var parentID *string
	var parentType *string
	if spec.ParentName == nil {
		// A root location is only placeable by an all-scoped create grant.
		if !create.All {
			return nil, ErrLocationForbidden
		}
	} else {
		parent, err := resolveCreateParent(ctx, tx, *spec.ParentName, read, create)
		if err != nil {
			return nil, err
		}
		parentID = &parent.ID
		parentType = &parent.LocationType
	}

	if err := p.validatePlacement(ctx, tx, spec.LocationType, parentType); err != nil {
		return nil, err
	}

	// An empty name means "generate one" (#687): resolved now, after the type
	// and the parent are both known, since the mint comes from the type's name
	// rule and the ordinal from siblings in this exact bucket.
	name := spec.Name
	generated := name == ""
	// nil unless the platform picked the name: an operator-typed name has no
	// ordinal the platform owns, and the column says so by being absent.
	var ordinal *int
	if generated {
		genName, n, err := generateNameForLocationType(ctx, tx, spec.LocationType, parentID, nil)
		if err != nil {
			return nil, err
		}
		name, ordinal = genName, &n
	}
	// The form's precondition (#702), checked under the lock that allocated the
	// number and before the insert. See CreateComponent's own call.
	if err := confirmDraftedName(spec.ExpectedName, ordinal, name); err != nil {
		return nil, err
	}

	// An empty label hands the LABEL's pen to the platform (#682); the
	// row is inserted with no label and stamped below.
	l, err := scanLocation(tx.QueryRow(ctx, `
		insert into location (name, label, location_type, parent_id, name_generated, ordinal, label_generated)
		values ($1, $2, (select id from `+refRows("location_type", spec.LocationType)+` location_type where `+catalogRefCol(spec.LocationType)+` = $3), $4, $5, $6, $7)
		returning `+locationCols,
		name, labelOrNull(spec.Label), spec.LocationType, parentID, generated, ordinal, strings.TrimSpace(spec.Label) == ""))
	if err != nil {
		return nil, mapLocationWriteErr(err)
	}
	if l, err = p.stampLocationLabel(ctx, tx, l); err != nil {
		return nil, err
	}
	if err := writeAuditRes(ctx, tx, actorID, "create", "location", l.ID, nil, l); err != nil {
		return nil, err
	}
	return l, nil
}

// UpdateLocation applies a patch to a location addressed by name, enforcing the
// three-way split: outside read scope is ErrLocationNotFound (404), readable but
// outside the action scope is ErrLocationForbidden (403). The old and new shapes
// are audited in the same transaction.
//
// Placement (a reparent) is NOT here (#627 Task 13): it is its own act,
// MoveLocation, gated by location:move. See that function's doc comment.
func (p *PG) UpdateLocation(ctx context.Context, actorID, name string, patch LocationPatch, read, action scope.Set) (*Location, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin update location: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}

	// A nil type patch keeps the ref column on name: the subselect gets NULL,
	// resolves nothing, and coalesce keeps the current value, same as before.
	typeRefCol := "name"
	if patch.LocationType != nil {
		typeRefCol = catalogRefCol(*patch.LocationType)
	}
	// A reclassify that leaves the location still platform-named (#687) may no
	// longer fit its old type's rule: a deck reclassified as a wing needs the
	// wing rule, not the one it was minted from. before.NameGenerated is the
	// read of record, so an operator-typed name (RenameLocation clears the flag
	// forever) is never touched by a reclassify.
	//
	// The guard is the classification CHANGING, not the field being present,
	// and that distinction is load-bearing rather than tidy: the console sends
	// location_type on every save (web/src/pages/Locations.tsx), so a presence
	// test would re-mint on an edit to the label alone, and with a lower
	// ordinal freed in the meantime by a rename that re-mint MOVES the name
	// under location:update with no rename asked for. That is the defect review
	// caught on the system tier one slice ago (ADR-0101); it is not repeated
	// here.
	var (
		namePatch    *string
		ordinalPatch *int
	)
	//
	// The cheap half of the comparison runs first and skips the resolve
	// entirely: a patch whose ref is the name or the uuid the row already
	// carries changes nothing, and that is what the console sends on every
	// ordinary save, so the common path costs no round trip at all. A ref that
	// LOOKS different still resolves, because a uuid and its name address one
	// row and only the id comparison can tell them apart.
	typePatchID, err := resolveLocationTypeID(ctx, tx, restatedType(before, patch.LocationType))
	if err != nil {
		return nil, err
	}
	// A reclassify is the third way into a placement (ADR-0030), so the final
	// type is checked against the parent the row already has, the same refusal
	// a move to that parent would get. Only an actual change is checked: the
	// console restates the type on every save, and a grandfathered placement
	// stays untouched until an operator edits its type.
	if typePatchID != nil && *typePatchID != before.LocationTypeID {
		if err := p.validateReclassify(ctx, tx, *typePatchID, before.ParentID); err != nil {
			return nil, err
		}
		if err := p.validateChildrenUnder(ctx, tx, before.ID, *typePatchID); err != nil {
			return nil, err
		}
	}
	if typePatchID != nil && before.NameGenerated && *typePatchID != before.LocationTypeID {
		newName, newOrdinal, err := generateNameForLocationType(ctx, tx, *typePatchID, before.ParentID, &before.ID)
		if err != nil {
			return nil, err
		}
		namePatch, ordinalPatch = &newName, &newOrdinal
	}
	setLabel, labelVal := labelPatch(patch.Label)
	after, err := scanLocation(tx.QueryRow(ctx, `
		update location set
			name    = coalesce($5, name),
			ordinal = coalesce($6::integer, ordinal),
			-- Two parameters rather than one overloaded: $7 says whether the
			-- caller named the field, $2 is the value, and an empty or
			-- whitespace-only value is already SQL NULL by the time it gets here
			-- (labelOrNull, ADR-0118). Clearing it hands the pen back ($4, #682).
			label  = case when $7::boolean then $2 else label end,
			label_generated = $4,
			location_type = coalesce((select id from location_type where `+typeRefCol+` = $3), location_type),
			updated_at    = now()
		where id = $1
		returning `+locationCols,
		before.ID, labelVal, patch.LocationType,
		labelPen(before.LabelGenerated, patch.Label), namePatch, ordinalPatch, setLabel))
	if err != nil {
		return nil, mapLocationWriteErr(err)
	}
	// A reclassify changes the location_type facts a rule reads, and clearing
	// the label hands the pen back; both are settled by now (#682).
	if after, err = p.stampLocationLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	// What a component or system reads for .LocationLabel is this location's
	// read ladder, so the cascade fires on the LADDER moving rather than on the
	// column moving: clearing a typed label hands the pen back and the ladder
	// falls through to the name, which is a different string for every row
	// below even though the column ends up empty. Compared after the stamp,
	// because the stamp is what settles the column (#685).
	if locationReadLabel(before) != locationReadLabel(after) {
		if err := p.cascadeLocationLabels(ctx, tx, after.ID); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "update", "location", after.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit update location: %w", err)
	}
	return after, nil
}

// validateReclassify checks a location retyped in place: newTypeID against the
// type of the parent the row currently sits under (nil parentID is a root
// placement). It resolves both to the names validatePlacement and its
// PlacementError speak.
func (p *PG) validateReclassify(ctx context.Context, q querier, newTypeID string, parentID *string) error {
	var newType string
	if err := q.QueryRow(ctx, `select name from location_type where id = $1`, newTypeID).Scan(&newType); err != nil {
		return fmt.Errorf("storage: load location_type %q: %w", newTypeID, err)
	}
	var parentType *string
	if parentID != nil {
		var pt string
		if err := q.QueryRow(ctx, `select t.name from location l join location_type t on t.id = l.location_type where l.id = $1`, *parentID).Scan(&pt); err != nil {
			return fmt.Errorf("storage: load parent type of location %q: %w", *parentID, err)
		}
		parentType = &pt
	}
	return p.validatePlacement(ctx, q, newType, parentType)
}

// validateChildrenUnder checks the direct children of a location being retyped
// in place: each child's type must admit newTypeID as a parent (an empty
// allowed set is unconstrained). The first offending child type, in name order,
// is the PlacementError. Grandchildren sit under their own parent, not this
// one, so they are not checked.
func (p *PG) validateChildrenUnder(ctx context.Context, q querier, id, newTypeID string) error {
	var newType string
	if err := q.QueryRow(ctx, `select name from location_type where id = $1`, newTypeID).Scan(&newType); err != nil {
		return fmt.Errorf("storage: load location_type %q: %w", newTypeID, err)
	}
	rows, err := q.Query(ctx, `
		select distinct t.name from location c join location_type t on t.id = c.location_type
		where c.parent_id = $1 order by t.name`, id)
	if err != nil {
		return fmt.Errorf("storage: load child types of location %q: %w", id, err)
	}
	childTypes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("storage: load child types of location %q: %w", id, err)
	}
	for _, ct := range childTypes {
		if err := p.validatePlacement(ctx, q, ct, &newType); err != nil {
			return err
		}
	}
	return nil
}

// restatedType returns nil for a type ref that re-states what the row already
// carries, so the caller can skip resolving it. It compares against whichever
// form the ref is written in, the pair every catalog reference is addressed by
// (ADR-0062): a name against the row's name, a uuid against the row's id.
//
// It is a fast path, not a correctness one, and only in the safe direction: a
// ref it lets through is resolved and compared by id anyway, so the two written
// forms of one row still settle as unchanged. What it buys is the console's
// every-save shape, which restates the type the row already has, no longer
// costing a round trip to learn that.
func restatedType(before *Location, ref *string) *string {
	if ref == nil || *ref == "" {
		return nil
	}
	if *ref == before.LocationType || *ref == before.LocationTypeID {
		return nil
	}
	return ref
}

// resolveLocationTypeID resolves a location_type patch field (a name or a uuid)
// to the row's uuid, so a caller can ask whether the classification actually
// CHANGED before acting on it.
//
// A ref that names no row resolves to nil rather than to an error, which looks
// like swallowing one and is not: the UPDATE below keeps the current type for
// an unresolved ref (its coalesce over a NULL subselect), and that has been
// this path's behavior since it was written. Refusing it is a defensible change
// and is not this slice's; making the two disagree, so a nameless ref refused
// here but was accepted there, would be a third behavior nobody chose.
func resolveLocationTypeID(ctx context.Context, q querier, ref *string) (*string, error) {
	if ref == nil || *ref == "" {
		return nil, nil
	}
	var id string
	err := q.QueryRow(ctx, `select id from `+refRows("location_type", *ref)+` location_type where `+catalogRefCol(*ref)+` = $1`, *ref).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: resolve location_type %q: %w", *ref, err)
	}
	return &id, nil
}

// MoveLocation re-parents a location addressed by name, the same three-way scope
// split as UpdateLocation, in its own transaction with its own DISTINCT audit
// verb ("move", not "update"). Its own act, not a PATCH field (#627 Task 13),
// for the reason the ADR states on component and system: a PATCH that cleared
// parent_id used to lift a row out of every subtree scope with no check, while
// creating the same root requires an all-scoped grant. A location's own
// UpdateLocation never had that hole (its ParentName patch always resolved the
// new parent unconditionally, so it could only ever move the location to
// somewhere that resolved, never clear it), so this split closes no bug here;
// it exists so placement is one authorization act across all three tiers, the
// same custom method with the same permission shape, rather than the odd one
// out. Placement is checked before the cycle guard: a rejected placement (a
// type mismatch) is reported as PlacementError even when the target parent also
// happens to be a descendant, so the caller sees the more specific, actionable
// reason.
//
// MoveLocation does NOT gain a clear-to-root capability: an explicit empty
// ParentName resolves nothing (ErrParentNotFound, a 404 since #1343, the same
// answer as any parent that does not exist). Component and
// system DO gain a guarded clear-to-root under their own :move (see
// MoveComponent); this is the one deliberate asymmetry the ADR documents rather
// than closes, because adding clear-to-root to locations is a product capability
// nobody has asked for, not a security fix.
//
// A reparent changes what every component and system placed in the subtree
// resolves its variables to, so it evaluates them again as a variable write
// does (ownersMoved, #3255), retried whole on a deadlock abort.
func (p *PG) MoveLocation(ctx context.Context, actorID, name string, move LocationMove, read, action scope.Set) (*Location, error) {
	ctx = placeRightsGiven(ctx, read, action)
	return retryDeadlock(ctx, func() (*Location, error) {
		return p.moveLocationOnce(ctx, actorID, name, move, read, action)
	})
}

// moveLocationOnce is one attempt at MoveLocation's transaction.
func (p *PG) moveLocationOnce(ctx context.Context, actorID, name string, move LocationMove, read, action scope.Set) (*Location, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin move location: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockPlacementWrite(ctx, tx); err != nil {
		return nil, err
	}

	before, err := p.resolveForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}

	parentID := before.ParentID
	if move.ParentName != nil {
		// The create's own resolver (#1964): ambiguity judged inside action
		// (ruling 2, #627), and a parent outside read answers what a parent
		// that does not exist answers, so a move cannot probe names either.
		newParent, err := resolveCreateParent(ctx, tx, *move.ParentName, read, action)
		if err != nil {
			return nil, err
		}
		if err := p.validatePlacement(ctx, tx, before.LocationType, &newParent.LocationType); err != nil {
			return nil, err
		}
		desc, err := p.locationIsDescendant(ctx, tx, before.ID, newParent.ID)
		if err != nil {
			return nil, err
		}
		if desc {
			return nil, ErrLocationCycle
		}
		parentID = &newParent.ID
	}

	// A reparent changes the placement BUCKET, which is one of the mint's two
	// inputs, so a still-platform-owned name is re-minted in the destination
	// (#687). The other input, the type's rule, is unchanged by a move, so the
	// rule is simply re-read for the same type.
	//
	// Guarded on the bucket actually moving, not merely on the row being
	// platform-named: a no-op move (a nil ParentName, this verb's documented
	// no-op) changes no input to the mint, and re-minting anyway would move the
	// NAME whenever a lower ordinal had been freed in the meantime. That is the
	// reclassify defect ADR-0101 records wearing the other verb's clothes, and
	// MoveSystem now carries the same guard: it was left wide when this arm was
	// written, on the belief that narrowing it would move an existing expected
	// value, which was false (systems gained generated names one slice earlier
	// on the same unmerged branch, so every value at risk was that branch's own).
	// The two arms spell the comparison differently because the two kinds do
	// not have the same number of buckets: a location has TWO and the parent is
	// the whole of the distinction, so comparing the parent IS comparing the
	// bucket, while a system has three with a parent winning over a location,
	// so its arm compares the nameScope bucket the two placements resolve to.
	var (
		namePatch    *string
		ordinalPatch *int
	)
	if before.NameGenerated && !sameOptional(before.ParentID, parentID) {
		newName, newOrdinal, err := generateNameForLocationType(ctx, tx, before.LocationTypeID, parentID, &before.ID)
		if err != nil {
			return nil, err
		}
		namePatch, ordinalPatch = &newName, &newOrdinal
	}
	// A move changes which placement bindings reach the places below
	// (#3514), so the collectors their endpoints leave and land on both hear.
	reachBefore, err := placementReach(ctx, tx, "location", &before.ID)
	if err != nil {
		return nil, err
	}
	// A move under a service that matches gives it what is placed here to
	// match (#3760).
	matchedBefore, err := servicesOver(ctx, tx, &before.ID)
	if err != nil {
		return nil, err
	}
	if !sameOptional(before.ParentID, parentID) {
		// Everything placed in it goes along.
		if err := refuseSharedAlong(ctx, tx, func() ([]string, []string, error) { return placedUnder(ctx, tx, before.ID) }); err != nil {
			return nil, err
		}
	}
	watch, err := watchPlaces(ctx, tx, locationTable, before.ID)
	if err != nil {
		return nil, err
	}
	after, err := scanLocation(tx.QueryRow(ctx, `
		update location set
			parent_id = $2,
			name      = coalesce($3, name),
			-- The number the new name was minted from, recorded with it: a move
			-- changes the bucket, so the old bucket's ordinal is no more true of
			-- the row than the old name was.
			ordinal   = coalesce($4::integer, ordinal),
			updated_at = now()
		where id = $1
		returning `+locationCols,
		before.ID, parentID, namePatch, ordinalPatch))
	if err != nil {
		return nil, mapLocationWriteErr(err)
	}
	// A re-minted name is a fact a label rule reads (.Name), so a
	// platform-owned label follows it (#682), and so does everything placed
	// here when the rename moved what this location READS as (#685). The same
	// two steps in the same order RenameLocation runs, for the same reason: a
	// move that re-mints IS a rename, it is just not the operator's.
	if before.Name != after.Name {
		if after, err = p.stampLocationLabel(ctx, tx, after); err != nil {
			return nil, err
		}
		if locationReadLabel(before) != locationReadLabel(after) {
			if err := p.cascadeLocationLabels(ctx, tx, after.ID); err != nil {
				return nil, err
			}
		}
	}
	reachAfter, err := placementReach(ctx, tx, "location", &after.ID)
	if err != nil {
		return nil, err
	}
	matchedAfter, err := servicesOver(ctx, tx, &after.ID)
	if err != nil {
		return nil, err
	}
	if err := guardMatchedMove(ctx, tx, matchedBefore, matchedAfter, func() ([]string, []string, error) {
		return placedUnder(ctx, tx, after.ID)
	}, move.Match); err != nil {
		return nil, err
	}
	if err := watch.gained(ctx, tx); err != nil {
		return nil, err
	}
	if err := p.guardMovedSecrets(ctx, tx, reachBefore, reachAfter, move.Secrets); err != nil {
		return nil, err
	}
	if err := claimMovedSimAddresses(ctx, tx, reachBefore, reachAfter); err != nil {
		return nil, err
	}
	if err := announceMoved(ctx, tx, reachBefore, reachAfter); err != nil {
		return nil, err
	}
	// A reparent changes the location chain every component below resolves its
	// secrets along, so each outpost collecting one of them hears.
	if !sameOptional(before.ParentID, after.ParentID) {
		if err := announceOutpostsOf(ctx, tx, subtreeLocationOutpostsSQL, after.ID); err != nil {
			return nil, err
		}
	}
	if !sameOptional(before.ParentID, after.ParentID) {
		const placed = `with recursive sub(id) as (select $1::uuid union all select l.id from location l join sub on l.parent_id = sub.id)
			cycle id set cyc using path `
		comps, err := queryIDs(ctx, tx, placed+`select c.id::text from component c where c.location_id in (select id from sub)`, after.ID)
		if err != nil {
			return nil, err
		}
		systems, err := queryIDs(ctx, tx, placed+`select s.id::text from system s where s.location_id in (select id from sub)`, after.ID)
		if err != nil {
			return nil, err
		}
		if err := p.ownersMoved(ctx, tx, comps, systems); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "move", "location", after.ID, before, after); err != nil {
		return nil, err
	}
	// A reparent recomputes both ancestor chains (#642), the one exception to
	// ":move never recomputes health" on this tier, and the same exception a
	// system's relocate already carries one level down. The location rollup reads
	// up through the location tree (locationsOver walks a system's
	// location upward, the rollup folds every system in a location's own
	// subtree downward), so a location with placed descendants moving to a new
	// parent really does change what its old and new ancestors' rollups read:
	// the chain it left has lost that whole subtree's contribution and the
	// chain it joined has gained it. A reparent that changes nothing (a nil
	// ParentName, the documented no-op) recomputes nothing, the same guard
	// MoveSystem's relocate applies.
	if reparented := !sameOptional(before.ParentID, after.ParentID); reparented {
		if err := p.recomputeMovedLocation(ctx, tx, ownerRef{ID: after.ID, Name: after.Name}, before.ParentID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit move location: %w", err)
	}
	return after, nil
}

// RenameLocation moves a location's name, scoped exactly as UpdateLocation is (the
// same read-then-action split, so an unreadable target is a non-disclosing
// not-found and a readable-but-unactionable one is forbidden).
//
// Separate from the patch because a rename is a separate act: it breaks the
// references an operator stored outside this system. Nothing inside breaks, because
// every arc that points at a location (a placement, a tag binding, a variable, a
// secret) stores the uuid, which is also why the audit row keys on that uuid rather
// than on the name it just moved.
//
// Placement is not revalidated: a name is not part of the placement rule, which
// reads location_type against the parent's.
func (p *PG) RenameLocation(ctx context.Context, actorID, name, newName string, read, action scope.Set, validateOnly bool) (*Location, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin rename location: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}
	if err := ValidateName("location", newName); err != nil {
		return nil, err
	}
	// name_generated is cleared here whether or not it was already set (#686),
	// the same freeze a component's and a system's rename applies: an operator
	// who types a name is claiming the pen for good, and :resetName is the only
	// way back. The ordinal goes with it (#687): the platform owns no number for
	// a name it did not pick, and absent is how that is written down.
	after, err := scanLocation(tx.QueryRow(ctx,
		`update location set name = $2, name_generated = false, ordinal = null, updated_at = now() where id = $1 returning `+locationCols,
		before.ID, newName))
	if err != nil {
		return nil, mapLocationWriteErr(err)
	}
	// .Name is a fact a rule can read, so a platform-owned label follows the
	// rename (#682).
	if after, err = p.stampLocationLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	// And so does everything placed here, when the rename moved what this
	// location READS as: an unlabelled location reads as its name, which is the
	// state every shipped fleet is in (#685).
	if locationReadLabel(before) != locationReadLabel(after) {
		if err := p.cascadeLocationLabels(ctx, tx, after.ID); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "rename", "location", after.ID, before, after); err != nil {
		return nil, err
	}
	// validateOnly is the dry run (:rename validate_only): every check above,
	// the unique index included, has run against the real rows, and the
	// deferred rollback writes nothing, audit row and outpost notice included.
	if validateOnly {
		return after, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit rename location: %w", err)
	}
	return after, nil
}

// ResetLocationName hands the pen back to the platform (#687), the location
// tier's twin of ResetSystemName: it regenerates the name from the location's
// CURRENT type rule and parent, the exact rule a nameless create applies, and
// marks the result name_generated again, recording the ordinal it was minted
// from. It does not matter whether the name was already platform-owned or an
// operator had typed one: either way the answer is a fresh mint. Scoped exactly
// as RenameLocation (the same read-then-action split), because it is the same
// act from the permission's point of view: it changes the name, gated by
// location:rename, no new token.
//
// A type with no name rule is refused (ErrLocationTypeNoNameRule -> 422) rather
// than left half-reset, which is what this verb did for EVERY type for one
// slice (#686 shipped the pen and the verbs ahead of the generator). The
// refusal is not a gap: a building's name is ground truth an operator holds, so
// a reset that invented one would be worse than declining, and a reset that
// silently kept the operator's name while claiming the pen would be a lie about
// who owns the field.
//
// The target resolves first, so an operator learns "this type cannot generate a
// name" only about a location they can actually see and rename; an unreadable
// one is still the non-disclosing 404 it would be for any other act.
//
// The audit verb is "reset", distinct from "rename": the row records what
// actually happened (the platform picked the name, not the caller), the same
// reasoning that gave move its own verb apart from update.
func (p *PG) ResetLocationName(ctx context.Context, actorID, name string, read, action scope.Set) (*Location, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("storage: begin reset location name: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := p.resolveForAction(ctx, tx, name, read, action)
	if err != nil {
		return nil, err
	}
	newName, newOrdinal, err := generateNameForLocationType(ctx, tx, before.LocationTypeID, before.ParentID, &before.ID)
	if err != nil {
		return nil, err
	}
	after, err := scanLocation(tx.QueryRow(ctx,
		`update location set name = $2, name_generated = true, ordinal = $3, updated_at = now() where id = $1 returning `+locationCols,
		before.ID, newName, newOrdinal))
	if err != nil {
		return nil, mapLocationWriteErr(err)
	}
	// The same pair a rename settles, in the other direction: a fresh name is a
	// fact a rule reads, so a platform-owned label follows it, and so does
	// everything placed here when the read ladder moved (#682, #685).
	if after, err = p.stampLocationLabel(ctx, tx, after); err != nil {
		return nil, err
	}
	if locationReadLabel(before) != locationReadLabel(after) {
		if err := p.cascadeLocationLabels(ctx, tx, after.ID); err != nil {
			return nil, err
		}
	}
	if err := writeAuditRes(ctx, tx, actorID, "reset", "location", after.ID, before, after); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("storage: commit reset location name: %w", err)
	}
	return after, nil
}

// DeleteLocation removes a location addressed by name, with the same three-way
// scope split as update, and refuses while the location still has child
// locations (the "occupied" rule, for the structural children this slice knows
// about; placed systems and components join the check when they land).
func (p *PG) DeleteLocation(ctx context.Context, actorID, name string, read, action scope.Set) error {
	// Its variables go with it, re-evaluating what they reached, which can
	// cross a batch's locks: retried whole on a deadlock abort.
	_, err := retryDeadlock(ctx, func() (struct{}, error) {
		return struct{}{}, scopedDelete(ctx, p, locationConfig, actorID, name, read, action)
	})
	return err
}

// resolveForAction enforces the read-then-action scope split for a location
// (the shared helper); Create/Update use it.
func (p *PG) resolveForAction(ctx context.Context, q querier, name string, read, action scope.Set) (*Location, error) {
	return resolveScoped(ctx, q, locationConfig, name, read, action)
}

// LocationNameTaken reports whether name is already used within the placement
// a create would actually land in (#627: the unique constraint is scoped to
// placement, not global). A parentRef makes it a child location
// (location_parent_name_key); no parentRef (nil or "") is the root bucket
// (location_root_name_key), the only bucket a location has since it carries no
// located-at column of its own. Gated at the API by location:update. The
// parent resolves within read (location:read), while availability stays
// bucket-wide; see ComponentNameTaken (#3008).
func (p *PG) LocationNameTaken(ctx context.Context, name string, parentRef *string, read scope.Set) (bool, error) {
	var exists bool
	if parentRef != nil && *parentRef != "" {
		parent, err := resolvePlacementRef(ctx, p.pool, locationConfig, *parentRef, read)
		if err != nil {
			return false, err
		}
		if err := p.pool.QueryRow(ctx, `select exists(select 1 from location where parent_id = $1 and name = $2)`, parent.ID, name).Scan(&exists); err != nil {
			return false, fmt.Errorf("storage: location name taken: %w", err)
		}
		return exists, nil
	}
	if err := p.pool.QueryRow(ctx, `select exists(select 1 from location where parent_id is null and name = $1)`, name).Scan(&exists); err != nil {
		return false, fmt.Errorf("storage: location name taken: %w", err)
	}
	return exists, nil
}

// querier is the read surface shared by *pgxpool.Pool and pgx.Tx, so scope and
// lookup helpers run either standalone or inside a transaction. Query sits
// beside QueryRow because scopedByName needs it to detect a second matching row
// (an ambiguous bare name, #627) rather than silently taking the first the way
// QueryRow's single-row contract would.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// writeAuditRes records one write in the audit_log, in the caller's
// transaction, for the named resource. A nil old or new marshals to a SQL NULL
// (a create has no old, a delete no new). Shared by every entity gateway.
func writeAuditRes(ctx context.Context, tx pgx.Tx, actorID, verb, resource, resourceID string, old, new any) error {
	oldJSON, err := auditJSON(old)
	if err != nil {
		return err
	}
	newJSON, err := auditJSON(new)
	if err != nil {
		return err
	}
	newJSON = withProvenanceDetail(ctx, newJSON)
	// channel and client say how the action arrived (#1162): set on the context by
	// the MCP dispatch, null for a direct API call. agent names the agent an
	// agent token acts as (#1179), on the actor's behalf; null otherwise.
	channel, client := auditChannelFrom(ctx)
	// actor_username / real_actor_username denormalize the actor's IDENTIFIER at
	// write time, so the row still names its actor after that user is purged
	// (the foreign keys go null, the text remains). The identifier of a null id is
	// null.
	//
	// The order is bound as an expression rather than resolved in Go, which is the
	// one place userIdent's policy is not applied by userIdent itself:
	// this insert runs inside the CALLER's transaction on every operator write, so
	// a Go resolution would cost a second round trip there, and the alarm write
	// path pins its statement count as an exact equation (alarm_cost_test.go) that
	// counts this insert. user_ident_test.go holds the two shapes to the same
	// answer.
	if _, err := tx.Exec(ctx, `
		insert into audit_log (actor_user_id, real_actor_user_id, actor_username, real_actor_username, verb, resource, resource_id, old, new, channel, client, agent)
		values ($1, $2, `+userIdentSQL("$1")+`, `+userIdentSQL("$2")+`, $3, $4, $5, $6, $7, $8, $9, $10)`,
		nullize(actorID), nullize(realActorFrom(ctx)), verb, resource, resourceID, oldJSON, newJSON, channel, client, agentFrom(ctx)); err != nil {
		return fmt.Errorf("storage: write audit: %w", err)
	}
	return nil
}

// writeAuditDeletes records the delete of many rows of one resource in the
// audit_log, in the caller's transaction and one statement: the batch form of
// writeAuditRes for a delete, with olds[i] the image of ids[i] before it.
func writeAuditDeletes(ctx context.Context, tx pgx.Tx, actorID, resource string, ids []string, olds []any) error {
	return writeAuditMany(ctx, tx, actorID, "delete", resource, ids, olds, nil)
}

// writeAuditMany is the batch form of writeAuditRes: one statement for many
// rows of one resource and one verb. olds[i] is the image of ids[i] before, and
// news[i] the one after; news is nil for a verb that leaves none.
func writeAuditMany(ctx context.Context, tx pgx.Tx, actorID, verb, resource string, ids []string, olds, news []any) error {
	if len(ids) != len(olds) || (news != nil && len(news) != len(ids)) {
		return fmt.Errorf("storage: audit the %s of %d rows with %d images before and %d after", verb, len(ids), len(olds), len(news))
	}
	if len(ids) == 0 {
		return nil
	}
	render := func(all []any) ([]*string, error) {
		out := make([]*string, len(ids))
		for i, v := range all {
			b, err := auditJSON(v)
			if err != nil {
				return nil, err
			}
			if b == nil {
				return nil, fmt.Errorf("storage: audit the %s of %s %s with no image", verb, resource, ids[i])
			}
			s := string(b.([]byte))
			out[i] = &s
		}
		return out, nil
	}
	before, err := render(olds)
	if err != nil {
		return err
	}
	after, err := render(news)
	if err != nil {
		return err
	}
	channel, client := auditChannelFrom(ctx)
	if _, err := tx.Exec(ctx, `
		insert into audit_log (actor_user_id, real_actor_user_id, actor_username, real_actor_username, verb, resource, resource_id, old, new, channel, client, agent)
		select $1, $2, `+userIdentSQL("$1")+`, `+userIdentSQL("$2")+`, $9, $3, d.id, d.old, d.new, $6, $7, $8
		from unnest($4::text[], $5::jsonb[], $10::jsonb[]) with ordinality as d(id, old, new, n) order by d.n`,
		nullize(actorID), nullize(realActorFrom(ctx)), resource, ids, before, channel, client, agentFrom(ctx), verb, after); err != nil {
		return fmt.Errorf("storage: write audit: %w", err)
	}
	return nil
}

// auditJSON marshals a row image for audit_log, a jsonb column held as
// JSON bytes inline rather than base64 (inlineJSONBytes).
func auditJSON(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("storage: marshal audit: %w", err)
	}
	if b, err = inlineJSONBytes(v, b); err != nil {
		return nil, fmt.Errorf("storage: marshal audit: %w", err)
	}
	return b, nil
}

// mapLocationWriteErr translates Postgres constraint violations into the
// location sentinels: a unique-name clash and an unknown location_type FK are
// request faults the API reports as 409 and 400.
func mapLocationWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505": // unique_violation
			switch pgErr.ConstraintName {
			case idxLocationParentName:
				return ErrLocationExistsUnderParent
			case idxLocationRootName:
				return ErrLocationExistsAtRoot
			}
			return ErrLocationExists
		case "23502": // not-null: an unknown location_type name resolved to null
			if pgErr.ColumnName == "location_type" {
				return ErrUnknownType
			}
		case "23503": // foreign_key_violation
			if pgErr.ConstraintName == "location_location_type_fkey" {
				return ErrUnknownType
			}
		}
	}
	return fmt.Errorf("storage: location write: %w", err)
}

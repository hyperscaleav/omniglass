// Package scope is the pure ABAC scope resolver: given a user's grants and
// the role index, it computes visible_set(P, action) for a resource, the union
// (over only the grants whose role carries that action) of each grant's scope.
// It has no I/O: it answers "which scope roots", and the Storage Gateway expands
// those roots to a bound id set and injects the row filter. Keeping the
// resolution pure makes the over-permit fix (per-action, not a global union)
// unit-testable without a database.
package scope

import (
	"slices"

	"github.com/hyperscaleav/omniglass/internal/rbac"
)

// Scope operators. A grant's ScopeOp says HOW its ScopeID matches the tree.
// Empty is treated as OpSubtree (the default, and the value a row that predates
// the column carries), so every grant that omits an op means the plain subtree.
const (
	OpSubtree         = "subtree"           // root + descendants, every action
	OpSubtreeExclRoot = "subtree_excl_root" // root + descendants for read/create, descendants only for modify
	OpSelf            = "self"              // the root row only (read/update/delete); no descendants, no create-placement
)

// Grant is the scope-relevant view of a user's grant: the role it carries
// and the scope it confers. It mirrors storage.Grant without the storage
// dependency, so this package stays pure.
type Grant struct {
	Role      string
	ScopeKind string
	ScopeID   string // empty for the "all" scope
	// ScopeOp says how ScopeID matches the tree: OpSubtree (root + descendants),
	// OpSubtreeExclRoot (descendants only for modify, root kept for read/create, so
	// a deploy/integrator grant manages within a subtree without editing its own
	// boundary), or OpSelf (exactly the root row for read/update/delete, no
	// descendants and no create-placement, a leaf-lock on one node). Empty means
	// OpSubtree. Ignored for the "all" scope.
	ScopeOp string
}

// Set is a resolved scope. All true means every entity of the resource is in
// scope. Otherwise a row is in scope when it satisfies any of: it is one of IDs
// or structurally beneath one (the gateway expands the subtree); it is a strict
// descendant of an ExcludeRootIDs root (that root's own row is out for this
// action, descendants stay in); or its id is one of SelfIDs (matched exactly, no
// subtree walk). ExcludeRootIDs is a subset of IDs, populated only for the modify
// actions of a subtree_excl_root grant and only when no other grant covers that
// root inclusively (inclusive wins). SelfIDs carries self-op roots plus any root
// a self grant re-adds after an exclusion stripped it. All false with every list
// empty means nothing is in scope.
//
// LocationIDs and SystemIDs are how a grant reaches what sits in the place it
// names (ADR-4464), for every resource and every action alike. LocationIDs are
// locations whose systems, components, and what those own are in scope: those
// placed there or below, and the components in those systems wherever they are
// placed. SystemIDs are systems whose components are in scope, wherever those are
// placed: one step, so not a component's other systems and not a system inside
// that system. They are never compared with the target's own ancestors: the
// gateway matches a row by where it sits (placedCTEs in internal/storage).
//
// Resource is the resource Resolve resolved the set for, so the gateway can ask
// Covers whether the set may be checked against the table in front of it (#754):
// an empty set resolved for a resource the table's tier cannot contain is a
// wiring mistake, not an empty grant, and the two look identical otherwise. A set
// built by hand (the all set a system path passes, a test fixture) leaves it
// empty and carries no resolution to check.
type Set struct {
	All            bool
	IDs            []string
	ExcludeRootIDs []string
	SelfIDs        []string
	LocationIDs    []string
	SystemIDs      []string
	Resource       string
}

// Empty reports whether the set admits nothing (no all flag, no roots of any op,
// no place whose contents it reaches).
func (s Set) Empty() bool {
	return !s.All && len(s.IDs) == 0 && len(s.SelfIDs) == 0 && len(s.LocationIDs) == 0 && len(s.SystemIDs) == 0
}

// WithRoots is s with every root its grants leave out put back: the whole place
// a role applies to, where s is the part of it an action may change. A row in
// WithRoots and not in s is one the caller knows of and may not act on.
func (s Set) WithRoots() Set {
	s.ExcludeRootIDs = nil
	return s
}

// AdmitsChain reports whether one row is inside s, judged from its ancestry:
// chain is the row's own id first, then its ancestors in any order (an empty
// chain is a row that does not exist). It is inScopeTree's rule with the walk
// already done, so a caller judging many users against one row walks
// the tree once and resolves each user here, purely (#1341, the
// queue-time recipient filter): the row is a self root, or it or an ancestor
// is an inclusive subtree root, or a strict ancestor is an excluded root. It
// ignores LocationIDs and SystemIDs: a chain is one tier's ancestry and does not
// say where the row sits, so a set that reaches it only by its place admits
// nothing here (fail closed). AdmitsPlacement is that half (#2554).
func (s Set) AdmitsChain(chain []string) bool {
	if s.All {
		return true
	}
	if len(chain) == 0 {
		return false
	}
	excluded := make(map[string]bool, len(s.ExcludeRootIDs))
	for _, id := range s.ExcludeRootIDs {
		excluded[id] = true
	}
	inclusive := make(map[string]bool, len(s.IDs))
	for _, id := range s.IDs {
		if !excluded[id] {
			inclusive[id] = true
		}
	}
	for _, id := range s.SelfIDs {
		if id == chain[0] {
			return true
		}
	}
	for i, id := range chain {
		if inclusive[id] || (i > 0 && excluded[id]) {
			return true
		}
	}
	return false
}

// AdmitsPlacement reports whether a system or component that sits in places is
// inside s because of where it sits, or s is all. places holds the locations it
// is in, each with those above it, and, for a component, the systems it is in
// (any order). A row that sits nowhere has none, and no place admits it. It is
// the other half of AdmitsChain; a caller admits a row when either does (#2554).
func (s Set) AdmitsPlacement(places []string) bool {
	if s.All {
		return true
	}
	roots := make(map[string]bool, len(s.LocationIDs)+len(s.SystemIDs))
	for _, id := range append(slices.Clone(s.LocationIDs), s.SystemIDs...) {
		roots[id] = true
	}
	return slices.ContainsFunc(places, func(id string) bool { return roots[id] })
}

// Resolve computes visible_set(P, action) for resource. A grant contributes only
// when its role carries resource:action (per the role index, including the :read
// floor) and its scope_kind can contain the resource. A scope_kind of "all"
// yields Set{All: true}; a kind naming a tier the resource sits on yields that
// scope id. A grant on a tier below the resource (a system scope does not confer
// location access) does not apply.
//
// One rule carries a grant to what sits in the place it names (ADR-4464), and it
// asks only where the resource sits, never which resource or action it is. A
// location grant reaches whatever sits on a system or a component (LocationIDs),
// and a system grant whatever sits on a component (SystemIDs). A self grant
// reaches nothing in its place. A subtree_excl_root grant on a location leaves
// out the location's own row alone, so what is placed there is in. On a system it
// reaches the components for exactly the actions it reaches the system for.
//
// tier is the rest of a deeper permission: Resolve(..., "audit", "read", "admin")
// counts only the grants that carry audit:read:admin, not a plain audit:read.
func Resolve(grants []Grant, idx rbac.RoleIndex, resource, action string, tier ...string) Set {
	return resolve(grants, func(role string) rbac.Set { return idx.Flatten([]string{role}) }, resource, action, tier...)
}

// resolve is Resolve over a lookup of a role's permissions, so a caller that
// resolves many permissions for the same grants (RightsOf) flattens each role
// once.
func resolve(grants []Grant, permissionsOf func(role string) rbac.Set, resource, action string, tier ...string) Set {
	kinds := applicableKinds(resource)
	permission := append([]string{resource, action}, tier...)
	// subtree_excl_root narrows only the modify actions; read and create-placement
	// keep the root so the holder can see the scope boundary and place children
	// under it. self is the root row for read/update/delete but NOT create: a
	// leaf-lock grants no authority to grow the tree under its node.
	excludes := action != "read" && action != "create"
	selfApplies := action != "create"
	set := Set{Resource: resource}
	seen := map[string]bool{} // a root already added to IDs (subtree ops)
	selfSeen := map[string]bool{}
	inclusive := map[string]bool{} // a root a subtree op admits in full for this action
	excluded := map[string]bool{}  // a root a subtree_excl_root op strips for this action
	self := map[string]bool{}      // a root a self op admits as its own row only
	inSystem, onComponent := kinds["system"], kinds["component"]
	add := func(ids []string, id string) []string {
		if slices.Contains(ids, id) {
			return ids
		}
		return append(ids, id)
	}
	for _, g := range grants {
		if !permissionsOf(g.Role).Allows(permission...) {
			continue // the role does not carry this action: the over-permit fix
		}
		if g.ScopeKind == "all" {
			set.All = true
			continue
		}
		if g.ScopeID == "" {
			continue // malformed
		}
		if g.ScopeOp != OpSelf {
			switch {
			case g.ScopeKind == "location" && (inSystem || onComponent):
				set.LocationIDs = add(set.LocationIDs, g.ScopeID)
			case g.ScopeKind == "system" && onComponent && (!excludes || g.ScopeOp != OpSubtreeExclRoot):
				set.SystemIDs = add(set.SystemIDs, g.ScopeID)
			}
		}
		if !kinds[g.ScopeKind] {
			continue // the resource does not sit on this tier
		}
		op := g.ScopeOp
		if op == "" {
			op = OpSubtree
		}
		if op == OpSelf {
			if selfApplies {
				self[g.ScopeID] = true
			}
			continue // self roots never enter IDs (no subtree expansion), and never grant create
		}
		if !seen[g.ScopeID] {
			seen[g.ScopeID] = true
			set.IDs = append(set.IDs, g.ScopeID)
		}
		if excludes && op == OpSubtreeExclRoot {
			excluded[g.ScopeID] = true
		} else {
			inclusive[g.ScopeID] = true
		}
	}
	// A subtree root is excluded from this action only when every subtree grant
	// naming it excludes it: an inclusive grant on the same root wins (a broader
	// parent grant is handled by the gateway's subtree expansion, not here).
	for _, id := range set.IDs {
		if excluded[id] && !inclusive[id] {
			set.ExcludeRootIDs = append(set.ExcludeRootIDs, id)
		}
	}
	// A self root contributes its own row unless a subtree op already admits that
	// row inclusively (then self is redundant). When a subtree_excl_root op stripped
	// the root for this action, the self grant re-adds exactly the row: the root
	// stays in ExcludeRootIDs (its subtree walk skips it) and joins SelfIDs (its row
	// matches by id). Deterministic order: emit in first-seen order over the grants.
	for _, g := range grants {
		id := g.ScopeID
		if g.ScopeOp != OpSelf || !self[id] || selfSeen[id] || inclusive[id] {
			continue
		}
		selfSeen[id] = true
		set.SelfIDs = append(set.SelfIDs, id)
	}
	return set
}

// Covers reports whether a scope RESOLVED for resource (Resolve's own
// resource argument, e.g. what a.scopeFor(ctx, "component", "read") was
// called with) can be checked against a target tree tier (a storage
// scopedConfig's own resource label: "component", "system", or "location").
// It is the query-time twin of Resolve's own applicableKinds. Most resources
// are scoped to exactly one tier, so Covers is only ever true for resource ==
// target there; secret, variable, and field are owned on the
// exclusive arc, so a grant at ANY of the three tree tiers can confer them,
// and the one resolved Set is checked against whichever tier the owner
// actually sits at. A caller that resolves a scope for one tier and checks it
// against a tier Covers says no for is comparing incompatible id spaces:
// inScopeTree walks the target's own ancestor chain, so the ids can never
// match, and the caller would be silently denied (or, on a write/advisory
// path, would leak a candidate fleet-wide) instead of being loudly caught.
// See resolveRef in internal/storage/scopedcrud.go, the caller of this.
//
// Blind spot: for the arc family (secret, variable, field),
// Covers admits ANY of location/system/component paired with that resource,
// with no way to tell whether the specific pairing a call site passed is the
// one the owner actually sits at. A resolveRef call site that named the
// right FAMILY (say "variable") but the wrong TIER within it (checking a
// variable-family scope against componentConfig when the owner it actually
// meant was a system) would pass Covers cleanly: this is exactly Critical
// A's shape, just inside the one family this guard cannot discriminate
// within. resolveVariableOwner and resolveSecretOwner are safe today only
// because each switch arm passes the config that matches the ownerKind it is
// already inside (the same self-evident construction scopedGet/resolveScoped
// rely on for the single-tier resources), not because Covers checked it.
func Covers(resource, target string) bool {
	return applicableKinds(resource)[target]
}

// applicableKinds returns the scope kinds that can contain a resource: the
// resource's own tier, or "all" alone for a fleet-wide resource. An unregistered
// resource gets the empty map, and Registered says no for it: every gated
// resource must land in one of the cases below, which
// TestEveryGatedResourceRegistersItsScope (internal/api) enforces over the live
// route set. It names the tiers a resource sits on, and Resolve works out from
// that alone what a grant on a location or a system above reaches, so a new
// resource follows the rule from the day it is registered (ADR-4464).
// interface and task are the exception:
// they are not tree entities of their own, they hang off a component (an
// interface owns a component, a task owns an interface), so they cascade through
// the COMPONENT tier. A component-scoped grant that carries endpoint:<action> /
// task:<action> confers that scope on the endpoint/task; the gateway then
// filters by "the owning component is in this component-tier scope". group joins
// as it lands.
func applicableKinds(resource string) map[string]bool {
	switch resource {
	case "location":
		return map[string]bool{"location": true}
	case "system":
		return map[string]bool{"system": true}
	case "alarm", "notification":
		// An alarm is owned by a component or by a system (#3204, ADR-3200),
		// and a notification is its alarm's: both tiers, each root matched
		// against its own tier's chain, the telemetry precedent below. Its
		// actions resolve from grants carrying alarm:acknowledge,
		// alarm:snooze or notification:retry, never from a component or
		// system update scope.
		return map[string]bool{"component": true, "system": true}
	case "component", "endpoint", "task", "command", "simulation":
		// An alarm hangs off a component (the thin-cut owner), so the component
		// tier is what can contain it, exactly as for an endpoint or a task. It
		// gets its own case rather than borrowing "component" because the ACTION
		// differs: an acknowledgement resolves from grants carrying
		// alarm:acknowledge, not from the component-update scope, so a role that
		// may acknowledge without editing components resolves correctly and a
		// wide component read never widens what may be acknowledged.
		//
		// A command is the same shape for the same reason (#749): it is issued TO
		// a component, and it resolves from grants carrying command:issue, so a
		// user that may command one room cannot command another it can
		// merely see. Registering it here is what makes command:issue resolvable
		// at all: without it the resource falls to the default below, every grant
		// but an all-scoped one resolves to the empty set, and a route fencing on
		// that set would deny every scoped issuer rather than fence them.
		//
		// The component tier ALONE, and not the three-tier arc the command table's
		// owner columns allow: the only route that issues one addresses a
		// component, and admitting location or system here would put roots in the
		// set that a component's own ancestor chain can never match (the tier
		// mismatch resolvePlacementRef records), while telling scope.Covers that a
		// command scope may be checked against those tables. A route that issues
		// to another tier adds that tier here, with a test.
		//
		// A simulation is its component's (ADR-4076): simulation:read and
		// simulation:update resolve from the grants that carry them, over the
		// components those same grants cover.
		//
		// A notification is about an alarm, so it is the alarm's case again
		// (#618): notification:retry resolves on the component tier from the
		// grants carrying it.
		return map[string]bool{"component": true}
	case "assistant":
		// A person's own omnibot conversations (#2113): owned by a user,
		// not placed on any tier, and fenced by the owner predicate every query
		// carries, never by a scope set. No route resolves a scope for it, so
		// it records as fleet-wide: a decision, not an omission.
		return map[string]bool{"all": true}
	case "telemetry":
		// Pushed telemetry resolves on the component tier alone, the one
		// owner the push route accepts (ADR-0752; #3633 ended the system
		// owner of ADR-0422). The system and location tiers stay out, for
		// the command's reason (the ADR-0117 precedent): no push names
		// either, and such a root could never match a component's chain
		// while telling Covers a telemetry scope may be checked against its
		// table. It
		// resolves from telemetry:push rather than a read permission, since a
		// user often holds a wide read and a narrow write; the read
		// decides only which refusal the caller is owed.
		return map[string]bool{"component": true}
	case "secret", "variable", "field":
		// A secret, variable, or field value is owned on the exclusive arc
		// (location, system, or component), so a grant scoped to any of those
		// tiers can contain the owner: the gateway's inScopeTree walk resolves
		// the specific owner within it.
		return map[string]bool{"location": true, "system": true, "component": true}
	case "view":
		// view:read is the views binding's door (ADR-1830), never its fence: a
		// binding reads through its own kind's read scope (component:read,
		// system:read), so a view scope is never resolved, and registering it
		// fleet-wide records that decision. Any grant carrying it opens the
		// door; what lies behind is the kind's scope.
		return map[string]bool{"all": true}
	case "audit", "command_type", "component_type", "dashboard", "driver", "event_type", "file",
		"location_type", "metric_type", "outpost", "notification_target",
		"notification_type", "platform", "relationship_type", "user", "user_grant",
		"user_group", "product", "property_type", "role", "rule", "settings",
		"schedule", "severity_level", "standard", "system_type", "tag", "template",
		"vendor":
		// Fleet-wide: no tier contains these, so only an all-scoped grant confers
		// them and any other resolves to the empty set (the all-scope directory).
		// Resolve answers "all" before it consults this map, so listing it changes
		// no resolution: it is the registration that records the empty set as a
		// decision rather than an omission. A resource moving onto a tier moves out
		// of this case into its tier's, with a test.
		return map[string]bool{"all": true}
	default:
		return map[string]bool{}
	}
}

// Registered reports whether resource has an applicable-kind registration: a
// tier that can contain it, or the fleet-wide "all". An unregistered resource
// still resolves, to the empty set for every grant but an all-scoped one, which
// is a silent, total denial for scoped callers only (#754); the API's
// registration test fails make test on any gated permission naming one.
func Registered(resource string) bool {
	return len(applicableKinds(resource)) > 0
}

// FleetWide reports whether resource is registered as fleet-wide: no tier
// contains it, so only an all-scoped grant confers it.
func FleetWide(resource string) bool {
	return applicableKinds(resource)["all"]
}

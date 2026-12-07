package storage

import (
	"fmt"
	"strings"
)

// UnfitBinding is one binding a rule edit would leave not fitting its rule:
// its point as a refusal names it ("component w-1", "product x"), the owner
// row whose read decides whether a caller may be told of it (OwnerKind
// "component" or "system" and its id; "" for a catalog point, a product,
// standard or transport, which any rule reader may be told of), and why it no
// longer fits.
type UnfitBinding struct {
	Display   string
	OwnerKind string
	OwnerID   string
	Why       string
}

// RuleBindingsUnfitError is a rule edit refused because bindings of the rule
// would no longer fit it as the edit leaves it (#3329): every such binding,
// in id order, unredacted, and the tier's invalid-rule sentinel it unwraps
// to. A refusal shown to a caller names only a binding it may read (the API
// redacts the rest), never a count.
type RuleBindingsUnfitError struct {
	Sentinel error
	Bindings []UnfitBinding
}

func (e *RuleBindingsUnfitError) Error() string {
	if len(e.Bindings) == 0 {
		return e.Refusal(nil)
	}
	return e.Refusal(&e.Bindings[0])
}

func (e *RuleBindingsUnfitError) Unwrap() error { return e.Sentinel }

// Refusal is the refusal naming b, or naming no binding when b is nil.
func (e *RuleBindingsUnfitError) Refusal(b *UnfitBinding) string {
	if b == nil {
		return fmt.Sprintf("%s: a binding of the rule no longer fits it as edited; change or lift the bindings first", e.Sentinel)
	}
	return fmt.Sprintf("%s: its binding to %s no longer fits the rule: %s; change or lift it first", e.Sentinel, b.Display, b.Why)
}

// unfitBindings gathers a rule edit's unfit bindings, refusing with the
// tier's sentinel when any were added.
type unfitBindings struct {
	sentinel error
	list     []UnfitBinding
}

func (u *unfitBindings) add(display, ownerKind, ownerID string, why error, prefixes ...error) {
	msg := why.Error()
	for _, p := range prefixes {
		msg = strings.TrimPrefix(msg, p.Error()+": ")
	}
	u.list = append(u.list, UnfitBinding{Display: display, OwnerKind: ownerKind, OwnerID: ownerID, Why: msg})
}

func (u *unfitBindings) err() error {
	if len(u.list) == 0 {
		return nil
	}
	return &RuleBindingsUnfitError{Sentinel: u.sentinel, Bindings: u.list}
}

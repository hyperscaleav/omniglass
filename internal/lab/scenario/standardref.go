package scenario

import (
	"fmt"
	"strings"
)

// A size is a variant of one design (#3391): the university's classroom is
// one standard whose small, medium and large variants are standards of their
// own hanging off it (small-classroom off classroom). A reference to a
// standard names it alone (lecture-hall) or as its parent and its variant
// (classroom/small), the variant either its size (small, for small-classroom)
// or its full name (auditorium/lecture-hall).

// StandardRef is the manifest standard ref names: a standard the manifest
// builds, by its own name or as parent/variant, where the variant is the
// standard named variant or variant-parent whose template hangs off parent.
// Anything else is refused.
func (m *Manifest) StandardRef(cat Catalog, ref string) (string, error) {
	builds := func(name string) bool {
		for _, s := range m.Standards {
			if s.Name.Name == name {
				return true
			}
		}
		return false
	}
	parent, variant, isVariant := strings.Cut(ref, "/")
	if !isVariant {
		if !builds(ref) {
			return "", fmt.Errorf("scenario %s builds no standard %q", m.Name, ref)
		}
		return ref, nil
	}
	if parent == "" || variant == "" {
		return "", fmt.Errorf("standard %q: want a name or parent/variant", ref)
	}
	for _, name := range []string{variant, variant + "-" + parent} {
		if !builds(name) {
			continue
		}
		if st, ok := cat.Standard(name); ok && st.Parent == parent {
			return name, nil
		}
	}
	return "", fmt.Errorf("scenario %s builds no variant %q of standard %q", m.Name, variant, parent)
}

// VariantRef is how a standard is named as a variant: parent/size when it is
// named size-parent, parent/name when its template hangs off a parent under
// another name, and its name alone when it hangs off none.
func VariantRef(cat Catalog, name string) string {
	st, ok := cat.Standard(name)
	if !ok || st.Parent == "" {
		return name
	}
	if size, cut := strings.CutSuffix(name, "-"+st.Parent); cut && size != "" {
		return st.Parent + "/" + size
	}
	return st.Parent + "/" + name
}

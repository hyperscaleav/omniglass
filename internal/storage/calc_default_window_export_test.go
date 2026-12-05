package storage

import "context"

// ExportDefaultWindowOf resolves an owner's default window (#3172): its
// canonical window, its zone, and where it came from. A system owner is
// resolved down its own cascade, as a system rule's fold reads it.
func (p *PG) ExportDefaultWindowOf(ctx context.Context, kind, id string) (string, string, string, error) {
	dw, err := resolveDefaultWindow(ctx, p.pool, calcOwner{kind: kind, id: id})
	if err != nil {
		return "", "", "", err
	}
	return dw.w.String(), dw.w.Zone(), dw.from, nil
}

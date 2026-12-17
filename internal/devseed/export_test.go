package devseed

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/lab/scenario"
	"github.com/hyperscaleav/omniglass/internal/secret"
	"github.com/hyperscaleav/omniglass/internal/seed"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// The fixture nearly every database test here starts from, seeded once per
// test binary into a derived template and cloned per test (#1537): the boot
// seed. A test that VERIFIES seeding (idempotence, an option's effect) still
// runs the seed itself, from the boot-seeded clone where it can.

// BootSeededDSN is a fresh database holding the boot seed only.
func BootSeededDSN(t testing.TB) string {
	t.Helper()
	return storagetest.NewDSNFrom(t, "boot_seed", func(ctx context.Context, dsn string) error {
		return seedInto(ctx, dsn)
	})
}

// SecretProvider is the static provider every gateway in these tests opens
// with, so a secret one clone wrote reads back through any other.
func SecretProvider() storage.Option {
	return storage.WithSecretProvider(secret.NewStaticProvider(bytes.Repeat([]byte{0x7}, 32)))
}

func seedInto(ctx context.Context, dsn string) error {
	gw, err := storage.NewPG(ctx, dsn, SecretProvider())
	if err != nil {
		return fmt.Errorf("open gateway: %w", err)
	}
	defer gw.Close()
	if err := seed.Run(ctx, gw); err != nil {
		return fmt.Errorf("boot seed: %w", err)
	}
	return nil
}

// PlannedSender is one webhook sender a plan seeds (#1747).
type PlannedSender = plannedSender

// PlanSenders plans a scenario plan's webhook senders against the shipped
// simulator profiles and drivers, with no database.
func PlanSenders(p *scenario.Plan) ([]PlannedSender, error) { return shippedSenders(rowsOf(p)) }

// SeedPlanSenders seeds planned senders' secrets, endpoints and rooms.
var SeedPlanSenders = seedPlanSenders

// ScopedLabel is one component of a plan as the console labels it, with the
// room, system and name it is found by (#2847). System is "" for a component
// that fills no slot.
type ScopedLabel struct{ Label, Room, System, Component string }

// PlannedComponentLabels is every component of a plan as the console labels it:
// the seed's own label where it gives one, else the component type's label bare,
// which is how the platform reads a slot of one.
func PlannedComponentLabels(p *scenario.Plan) []ScopedLabel {
	typeLabels := componentTypeLabelsByProduct()
	var out []ScopedLabel
	for _, c := range rowsOf(p).Components {
		l := c.label(typeLabels)
		if l == "" {
			l = typeLabels[c.Product]
		}
		if l != "" {
			out = append(out, ScopedLabel{Label: l, Room: c.Room, System: c.System, Component: c.Name})
		}
	}
	return out
}

// ProductReports says whether a product's driver reads the key of it.
func ProductReports(product, key string) bool {
	for _, p := range fleetProducts() {
		if p.Name != product || p.Driver == "" {
			continue
		}
		sp, err := fleetDriverSpec(p.Driver)
		if err != nil {
			return false
		}
		for _, poll := range sp.Polls {
			for _, e := range poll.Emits {
				if e.Name == key {
					return true
				}
			}
		}
	}
	return false
}

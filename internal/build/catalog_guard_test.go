package build

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/seed"
)

// TestTestsDoNotBorrowTheSeedCatalog fails any *_test.go that names a seeded
// product SKU outside the files whose job is pinning the seed contract.
//
// The #802 catalog rename broke ~50 tests, and only ~15 of those were pins
// doing their job: the rest were behavior tests that had borrowed a seeded SKU
// ("a product classified display" spelled as a particular display) as a
// fixture of convenience. A behavior test that needs a product mints its own
// (storagetest.MintProduct); a test about the shipped catalog itself lives in
// a pin file below and derives its expectations from the embedded YAML. With
// both rules held, a future catalog change touches the YAML and the pin files
// and nothing else (#804).
//
// The SKU list is read from the seed's own render (seed.FactsJSON), the
// shipped products and the lab catalog's (ADR-3250), so the guard can never
// drift from the catalog it protects.
func TestTestsDoNotBorrowTheSeedCatalog(t *testing.T) {
	// The files allowed to name a SKU: the seed's own contract pins and the
	// demo fleet, whose fixtures staff rooms with catalog products on purpose.
	pinFiles := map[string]bool{
		// Holds GET /lab/calendar to what a simulated Gaze camera acts out in
		// the room, so naming the simulator's own profile is what it tests (#2770).
		"internal/api/labcalendar_sim_test.go": true,
		// Holds a simulated component's simulation route to the identity of
		// the shipped Boreal Edge size it is, served by its family, so naming
		// the shipped products is what it tests (#2832).
		"internal/api/simfleet_identity_e2e_test.go": true,
		// Plants the Boreal Beam projector's declared faults through the
		// impairment route, which checks them against the family that
		// simulates the product, so naming the shipped product is what it
		// tests (#3175).
		"internal/api/impairment_faults_e2e_test.go": true,
		"internal/seed/seed_test.go":                 true,
		// Hold the lab catalog's own seeding and the upgrade that takes its
		// rows out of builtin, so naming its products is what they test
		// (ADR-3250).
		"internal/labcatalog/seed_test.go":    true,
		"internal/labcatalog/upgrade_test.go": true,
		// Holds each of the lab's services to the kind it is, and a kept lab
		// to the move onto those types, so naming them is what it tests (#3756).
		"internal/labcatalog/service_types_test.go": true,
		"internal/seed/facts_test.go":               true,
		"internal/devseed/devseed_test.go":          true,
		"internal/devseed/identity_test.go":         true,
		// The template dry-run holds the catalog's templates to the seeded
		// catalogs, so naming a seeded SKU is what it tests (#1323).
		"internal/template/check_test.go": true,
		// A system created with its slots builds to the lab's standards, whose
		// pins name the lab's products, so naming them is what these test
		// (#3289, ADR-3287).
		"internal/template/from_template_test.go":      true,
		"internal/api/system_slots_create_e2e_test.go": true,
		// Attaches a slot's product through its driver, as the slots create test does.
		"internal/api/capacity_admission_more_e2e_test.go": true,
		// Pins the shipped UCC drivers to the simulated platform's own
		// answer, so naming the shipped product is what it tests (#1282).
		"internal/seed/ucc_drivers_test.go": true,
		// Polls the shipped ucc-rooms driver against the simulated platform's
		// pages and fans them out to bound owners (#2789).
		"internal/bus/fanout_paged_test.go": true,
		// The outpost rename carries the seeded platform rows by name, so
		// naming the shipped platform product is what it tests (#2059).
		"internal/storage/outpost_rename_migration_test.go": true,
		// Switches the simulated Ferrite PDU with the shipped
		// ferrite-pdu-api driver's rendered requests, so naming the shipped
		// product is what it tests (#1653).
		"internal/seed/ferrite_pdu_driver_test.go": true,
		// Turns a simulated Gantry switch's ports on and off with the shipped
		// gantry-poe-api driver's rendered requests, so naming the shipped
		// product is what it tests (#4168).
		"internal/seed/gantry_poe_driver_test.go": true,
		// Drives the shipped recording service driver against its simulated
		// service; a driver is named for its product, so the product id is
		// in the name it loads (#1363).
		"internal/outpost/run_recording_service_test.go": true,
		// States the class-signal floor for the shipped Newtron touch panel
		// on the running lab, so naming the product is what it tests, until
		// #1371 holds the floor for every class (#1494).
		"internal/lab/panel_floor_integration_test.go": true,
		// States the class-signal floor for the lab's seeded DSP, so naming
		// the shipped product is what it tests (#1493).
		"internal/lab/dsp_floor_integration_test.go": true,
		// Pins the shipped Kestrel and Polaris drivers to what their
		// simulated devices serve, so naming the shipped products is what
		// it tests (#2754).
		"internal/seed/vroom_talks_driver_test.go": true,
		// States the showcase floor for the corporate lab's conference
		// video bar, so naming the shipped product is what it tests (#2754).
		"internal/lab/videobar_talks_integration_test.go": true,
		// Holds the corporate lab to the tier gaps its world has, which are
		// keyed by the shipped product they cover, as devseed.TierGaps is (#2932).
		"internal/lab/lab_integration_test.go": true,
		// Reads the corporate lab's conference video bar off the live
		// simulator to prove the world reaches it, so naming the shipped
		// product is what it tests (#2773).
		"internal/lab/world_integration_test.go": true,
		// Reads the corporate lab's conference-room microphone, DSP and
		// amplifier off the live simulator to prove they read their room's
		// meeting, so naming the shipped products is what it tests (#2774).
		"internal/lab/room_audio_integration_test.go": true,
		// Reads the corporate lab's wireless microphone and the meeting
		// platform off the live simulator while a scripted problem breaks
		// them, so naming the shipped products is what it tests (#2769).
		"internal/lab/calendar_problems_integration_test.go": true,
		// Reads a conference room's devices and the meeting platform off the
		// live simulator on a clock offset into a meeting, so naming the
		// shipped platform is what it tests (#2800).
		"internal/lab/calendar_clock_offset_integration_test.go": true,
		// The lab's services that push (#3633): the scenario declares them, the
		// seed gives each its product, its record key and its relationships,
		// and the server times each shipped driver's quiet, so naming the
		// shipped products is what these test.
		"internal/lab/scenario/scenario_test.go":               true,
		"internal/lab/scheduling_calendar_integration_test.go": true,
		"internal/devseed/plan_test.go":                        true,
		"internal/storage/pushed_watch_test.go":                true,
		"internal/api/simfleet_e2e_test.go":                    true,
		"sim/simoutpost/pushers_integration_test.go":           true,
	}

	raw, err := seed.FactsJSON()
	if err != nil {
		t.Fatalf("render seed facts: %v", err)
	}
	var doc struct {
		Products []struct {
			ID string `json:"id"`
		} `json:"products"`
		LabProducts []struct {
			ID string `json:"id"`
		} `json:"lab_products"`
		ComponentTypes []struct {
			ID string `json:"id"`
		} `json:"component_types"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse seed facts: %v", err)
	}
	// A lab's products are the lab catalog's (ADR-3250).
	doc.Products = append(doc.Products, doc.LabProducts...)
	// The lab's booking and recording services share their names with the
	// component type each is (#3756). A test naming a type is using the
	// platform's vocabulary, not borrowing a product.
	types := map[string]bool{}
	for _, ct := range doc.ComponentTypes {
		types[ct.ID] = true
	}
	var skus []string
	for _, p := range doc.Products {
		if types[p.ID] {
			continue
		}
		// The three generics are the catalog's own fallback vocabulary
		// (unclassified writes resolve to them); a test naming one is using
		// the platform's floor, not borrowing a brand.
		if strings.HasPrefix(p.ID, "generic-") {
			continue
		}
		skus = append(skus, p.ID)
	}
	if len(skus) == 0 {
		t.Fatal("found no SKUs, which means this guard is not reading the catalog it thinks it is")
	}

	root := filepath.Join("..", "..")
	violations := map[string][]string{}
	err = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			switch info.Name() {
			case "node_modules", "dist", ".git", ".claude":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if pinFiles[rel] {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(src)
		// The simulator's tests name its own profiles (sim/component),
		// which share the seed's fictional model names but live in a separate
		// embedded catalog: a seed rename cannot break them. A simulator test
		// that reads the seed is borrowing it like any other.
		if strings.HasPrefix(rel, "sim/") && !strings.Contains(text, `"github.com/hyperscaleav/omniglass/internal/seed"`) {
			return nil
		}
		for _, sku := range skus {
			if strings.Contains(text, sku) {
				violations[rel] = append(violations[rel], sku)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	files := make([]string, 0, len(violations))
	for f := range violations {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		t.Errorf("%s borrows the seed catalog (%s); mint a product (storagetest.MintProduct) or move the pin into a designated pin file", f, strings.Join(violations[f], ", "))
	}
}

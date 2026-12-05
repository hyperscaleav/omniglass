---
title: "The lab catalog ships only with the lab, as local rows"
date: 2026-12-05
status: Accepted
summary: "The fictional omniglass-lab vendors, products and drivers, and every template naming one of them, leave the boot seed and the shipped template catalog for internal/labcatalog, which a lab writes as local rows through the audited operator path (create when absent, update when it differs, nothing when it matches) before its fleet, and a server in lab mode offers the lab's templates beside the shipped ones. The boot seed and the shipped templates carry only what every install needs. A one-time backfill takes an upgraded install's builtin copies out: deleted when nothing of the operator's names them, moved to local in place when something does, repointed to an existing local row of the same name. A test refuses a lab brand in internal/seed."
refs: [3250, 1431, 1432, 658]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [products and vendors](/admin-guide/catalog/products/), [drivers](/admin-guide/catalog/drivers/), [simulation](/concepts/collection/simulation/), [collection](/concepts/collection/#drivers-the-declarative-menu), [templates](/concepts/fleet/templates/), [create from a template](/user-guide/fleet-setup/templates/), [standards](/admin-guide/catalog/standards/)
- **Decision:** (#3250) The lab is a user of the catalog, not its author.
  1. **The boot seed ships what every install needs.** `internal/seed` keeps the Omniglass vendor,
     its own products, the generic product floor and the generic SNMP driver, and the shared
     vocabulary (metric, property, event and command types, component and system types, rules):
     none of those is tied to a fictional product. The 11 vendors, 33 products and 35 drivers of the
     omniglass-lab brand universe move to `internal/labcatalog`.
  2. **A lab writes them as local rows, the way an operator would.** `labcatalog.Seed` runs first in
     `devseed.SeedPlan` (both shipped scenarios, the dev fleet and `omniglass lab run`) and reads each
     row through the Storage Gateway: absent is a `Create*`, differing is an `Update*`, matching is
     nothing, every write audited. A kept lab is brought to this release's catalog on its next seed,
     and a re-seed of an up-to-date lab writes and audits nothing. It refuses to run over a builtin
     row of a lab name (a database the backfill has not migrated).
  3. **An upgraded install keeps nothing builtin of the lab's, and nothing dangles.** A one-time
     dbmate backfill, with the release's lab names frozen in it, takes each builtin lab row out: a
     product a component is of, a standard's slot accepts, or an operator product is built on; a
     driver an endpoint is attached through or a staying product names, or the only table read of
     an operator's delayed command type's target (#2891, whose driver-edit check would otherwise
     refuse every later edit); a vendor a staying product names, moves to `local` in place (`official` false), keeping its uuid. Everything else is
     deleted. A kept row whose name a `local` row already holds (one created before the platform
     shipped the name) is not moved: the operator's data is repointed at the local row, which the
     name already resolved to along the search path, and the builtin row is deleted.
  4. **The guard reads the lab catalog.** A test fails when any non-test file in `internal/seed`
     names a lab vendor, its label's brand, a lab product or a lab driver, the names taken from
     `internal/labcatalog` itself. The shipped command type that settles on a table read
     (`set-outlet`'s reboot) is checked by a test against every driver the binary carries, the
     shipped and the lab's, where the boot seed used to check it against its own drivers at boot.
  5. **The templates that name a lab product are the lab's too.** Every template that pins or fills
     with a lab product (the `mr55`..`mr98`, `ds55` and `ds75` variants, `training-room`, every
     component template, both system templates and the `meeting-floor` location template) moves to
     `internal/labcatalog/templates`. The shipped catalog keeps the standards an install builds to by
     component type. Templates are not rows, so a lab offers its own the way it runs: a server in lab
     mode (`--lab`, the lab-marked database) serves `labcatalog.Templates()`, the shipped files and
     the lab's loaded and validated as one catalog, so a lab variant hangs off its shipped parent
     (`mr55` off `meeting-room`). Any other server serves the shipped catalog alone. The lab's seed
     and scenarios resolve standards against the same catalog. A test refuses a lab name in
     `internal/template/catalog`, and the shipped catalog dry-runs clean on the boot seed alone.
- **Amended (#3284):** Every install offers a system template again: **Meeting Room**, built to the
  shipped **Simple Meeting Room** standard with its slots empty, which names no product
  ([ADR-3284](/developer/architecture/decisions/adr-3284/)). The lab's `mr55-system` and `ds55-system`
  retired for it, and the lab's `meeting-floor` puts a Meeting Room in each room.
- **Context:** The demo fleet's brands are fictional so the platform implies no affiliation
  (#658), but the boot seed upserted them into every production install as official rows: an
  operator's catalog opened on 33 products from companies that do not exist, read-only and
  undeletable. Namespace tiering (#1431, #1432) already gives an operator's own rows a home, so the
  lab, which is an operator of its own fleet, takes it. The template catalog named the same
  products: a production install listed sized variants and component, system and location
  templates it could only refuse to create from (a 422 for the missing product), so they follow
  the products (item 5, the architect's ruling of 2026-12-05).

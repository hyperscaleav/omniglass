#!/usr/bin/env bash
# Which jobs a push needs (#2597). The changes job in test.yml pipes the files a
# pull request changed to this script, with EVENT, ACTION and DRAFT from the
# event, and reads key=value lines back for its outputs:
#
#   docs   the docs checks have something to look at
#   go     Go lint and tests
#   web    web lint, typecheck and unit tests
#   gen    gen-drift (generated artifacts span Go, web and the generated docs)
#   image  the shared image build, e2e and smoke-lab
#
# A path is claimed by one area; a path no area claims counts as shared build
# config and runs everything, so a new top-level directory fails safe. A push to
# main or a release branch, a merge queue entry, a manual run, a PR marked ready
# for review, and a PR whose file list is empty (the lookup failed) run all five.
# A draft runs the unit jobs its files call for and never the image jobs.
set -euo pipefail

event=${EVENT:-pull_request}
action=${ACTION:-}
draft=${DRAFT:-false}

docs=false go=false web=false gen=false all=false n=0
while IFS= read -r f; do
  [ -n "$f" ] || continue
  n=$((n + 1))
  case "$f" in
    # Scripts are CI and build plumbing, so they run everything (release-ci.md).
    scripts/*)
      all=true ;;
    # Generated documentation is checked by gen-drift, so it is not docs only.
    docs/src/generated/* | docs/src/content/docs/reference/* | docs/src/content/docs/developer/architecture/data-model.md)
      docs=true gen=true ;;
    docs/* | *.md | .github/screenshots/* | .github/ISSUE_TEMPLATE/* | .github/PULL_REQUEST_TEMPLATE* | .github/CODEOWNERS | .claude/* | LICENSE | NOTICE)
      docs=true ;;
    # Files under web/ that Go tests and lints read, so a change to one runs the Go
    # jobs as well as the web ones (#3967): a walkthrough script is checked against the
    # docs that embed its recording, and the recorder, story and pnpm scripts have Go
    # tests. scripts/ci_changes_web_reads_test.go finds every such path in the Go
    # source and fails when one is missing here.
    web/e2e/walkthroughs/* | \
      web/e2e/marketing/shots.yaml | \
      web/e2e/marketing/compose/* | \
      web/e2e/*.sh | \
      web/e2e/*.mjs | \
      web/package.json | \
      web/pnpm-lock.yaml)
      web=true go=true ;;
    # The console files the docs lint reads for words an operator sees (operatorStrings
    # in internal/docslint), the route and nav lists tests compare with, and the
    # generated files the Go generators write and Go tests check.
    web/src/dev/* | \
      web/src/lib/alarms.ts | \
      web/src/lib/calc_names.gen.ts | \
      web/src/lib/catalog.ts | \
      web/src/lib/connections.gen.ts | \
      web/src/lib/groups.ts | \
      web/src/lib/label_order.fixture.json | \
      web/src/lib/slot_fit.fixture.json | \
      web/src/lib/nav.ts | \
      web/src/lib/products.ts | \
      web/src/lib/routemanifest.ts | \
      web/src/lib/sso_errors.gen.ts | \
      web/src/lib/shared_lists.gen.ts | \
      web/src/lib/system_from_standard.ts | \
      web/src/lib/system_page_reads.gen.ts | \
      web/src/lib/users.ts | \
      web/src/components/AddComponentFlow.tsx | \
      web/src/components/AlarmsPanel.tsx | \
      web/src/components/HealthHistory.tsx | \
      web/src/components/MembershipsField.tsx | \
      web/src/components/NotificationStatusPill.tsx | \
      web/src/components/OccurrenceList.tsx | \
      web/src/components/OccurrenceRow.tsx | \
      web/src/components/ReachabilityPanel.tsx | \
      web/src/components/RelationshipsPanel.tsx | \
      web/src/components/SimComponentDrawer.tsx | \
      web/src/components/SimFaultChip.tsx | \
      web/src/components/SimFaultMenu.tsx | \
      web/src/components/SimulationSection.tsx | \
      web/src/components/SnoozeButton.tsx | \
      web/src/components/SystemDetail.tsx | \
      web/src/components/endpointBlades.tsx | \
      web/src/pages/ComponentLeaf.tsx | \
      web/src/pages/GroupDetail.tsx | \
      web/src/pages/Groups.tsx | \
      web/src/pages/Products.tsx | \
      web/src/pages/Profile.tsx | \
      web/src/pages/RoleDetail.tsx | \
      web/src/pages/Roles.tsx | \
      web/src/pages/Rules.tsx | \
      web/src/pages/Simulation.tsx | \
      web/src/pages/SystemZoom.tsx | \
      web/src/pages/UserDetail.tsx | \
      web/src/pages/Users.tsx)
      web=true go=true ;;
    web/*)
      web=true ;;
    # The API spec is a Go output and the docs build reads it.
    api/openapi.yaml)
      go=true docs=true ;;
    *.go | go.mod | go.sum | db/* | internal/* | cmd/* | api/* | proto/*)
      go=true ;;
    *)
      all=true ;;
  esac
done

if [ "$event" != pull_request ] || [ "$action" = ready_for_review ] || [ "$n" -eq 0 ]; then
  all=true
  draft=false
fi
if [ "$all" = true ]; then
  docs=true go=true web=true
fi
if [ "$go" = true ] || [ "$web" = true ]; then gen=true; fi
if [ "$all" = true ]; then gen=true; fi

image=false
if [ "$draft" != true ] && { [ "$all" = true ] || [ "$go" = true ] || [ "$web" = true ]; }; then
  image=true
fi

printf 'docs=%s\ngo=%s\nweb=%s\ngen=%s\nimage=%s\n' "$docs" "$go" "$web" "$gen" "$image"

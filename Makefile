# The build flow for the single binary, and the gates. `make` only builds;
# running anything goes through the omniglass CLI (./bin/omniglass lab run,
# #1193). Production deploy is BYO Postgres; tests use ephemeral testcontainer
# Postgres.

.PHONY: preflight all lab test-lab test-lab-image scale-lab scale-measure perf-check perf-baseline query-cost fetch-build footprint lab-footprint compress-bench state-bench eval-bench eval-bench-merge build build-web web image gen gen-twice gen-proto gen-web adr-renumber migration migration-check test test-web test-short test-go test-go-storage test-go-devseed test-go-rest test-go-shards-check cross-build test-e2e bench clean-testcontainers tidy dev release-snapshot docs-shots docs-shots-check docs-shots-verify docs-walkthroughs bench-sim test-netadmin walkthroughs test-walkthroughs check-walkthroughs check-walkthroughs-deps marketing-shots test-marketing-shots demo test-demos probe probe-replay story story-publish test-go-bus test-go-evalbench

# The bare `make` (#1196) needs only Docker. From one Dockerfile and one tree
# it builds the image and exports this machine's own binary to
# bin/omniglass (the hostbin stage, cross-compiled for this OS and
# architecture), both stamped with one build id: the commit, plus a dirty
# marker and the build time for an uncommitted tree. The image is tagged
# omniglass:dev-<build id>, which `omniglass lab run` runs, and also
# omniglass:dev, a tag every checkout on a Docker host shares (the newest
# build anywhere wins it, #1422). `omniglass lab run` runs only the image
# whose version label is its own build id, so a lab always reflects the code
# it was built from; the lab never builds implicitly.
# BuildKit cache mounts keep a Go-only change to seconds. The image is built
# for this machine's architecture only; CI keeps the multi-arch build.
# SHARED_TAG=0 builds only the private omniglass:dev-<build id> and leaves
# omniglass:dev where it is. Every target below that builds through `all` and
# then runs a lab sets it: the lab they run is bin/omniglass, which runs its own
# build's private tag, so they never need the shared one, and building one must
# not swap the image other sessions on this host use. Only the bare `make`
# (and `make image`) tag omniglass:dev.
SHARED_TAG ?= 1
lab test-lab scale-lab scale-measure perf-check perf-baseline lab-footprint test-e2e walkthroughs test-walkthroughs check-walkthroughs marketing-shots test-marketing-shots demo story test-demos probe dev docs-shots docs-shots-check: SHARED_TAG := 0
.DEFAULT_GOAL := all
BUILD_ID := $(shell c=$$(git rev-parse --short HEAD 2>/dev/null || echo unknown); \
	if [ -n "$$(git status --porcelain 2>/dev/null)" ]; then c="$$c-dirty-$$(date -u +%Y%m%dT%H%M%SZ)"; fi; echo $$c)
# Screenshot builds stamp the newest release tag instead of BUILD_ID: a dirty
# build id is long and time-stamped, and the Version tile on Platform health
# would otherwise shift every baseline with it.
SHOTS_VERSION := $(shell git describe --tags --abbrev=0 2>/dev/null || echo $(BUILD_ID))
# A tag is a semver, which the lab takes for a release binary and would run by
# image digest; point it at the local image this build just tagged instead.
docs-shots docs-shots-check: BUILD_ID := $(SHOTS_VERSION)
docs-shots docs-shots-check: export OMNIGLASS_LAB_IMAGE := omniglass:dev-$(SHOTS_VERSION)
# Every build of the server stamps the hash of the evaluation code it was
# built from (#3620), so the capacity page shows the evaluation forecast only
# when the cost model was measured on that same code. cmd/evaluatorhash prints
# the hash; it reads files only. The Dockerfile and .goreleaser.yaml stamp the
# same variable; a plain go build has no stamp, and the page hides the forecast.
EVALUATOR_HASH_X := -X github.com/hyperscaleav/omniglass/internal/capacity.evaluatorHash
HOST_OS := $(shell uname -s | tr '[:upper:]' '[:lower:]' | sed -e 's/^mingw.*/windows/' -e 's/^msys.*/windows/' -e 's/^cygwin.*/windows/')
HOST_ARCH := $(shell uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')
# The Go version comes from go.mod alone (#2596); the Dockerfile has no default.
GO_VERSION := $(shell bash scripts/go-version.sh)
# SKIP_BUILD=1 reuses a prebuilt image and bin/omniglass (a CI job that loaded the
# shared build, #2597, or make fetch-build, #3960) instead of building: it only
# checks both are there. The image checked is the one the lab will run, the
# binary's own omniglass:dev-<build id> (or OMNIGLASS_LAB_IMAGE).
# EXTRA_CA_CERT names a PEM file with a certificate the image build also trusts
# for its downloads, for a machine behind a proxy that checks secure connections
# (#3962). Unset, the build command is the same as without it.
EXTRA_CA_CERT ?=
comma := ,
IMAGE_CA = $(if $(EXTRA_CA_CERT),--secret id=extra_ca$(comma)src="$(EXTRA_CA_CERT)")
all:
ifeq ($(SKIP_BUILD),1)
	@test -x bin/omniglass || { echo "SKIP_BUILD=1 but bin/omniglass is missing"; exit 1; }
	@v=$$(bin/omniglass --version | awk '{print $$NF}'); img=$${OMNIGLASS_LAB_IMAGE:-omniglass:dev-$$v}; \
		docker image inspect "$$img" >/dev/null 2>&1 || { echo "SKIP_BUILD=1 but image $$img is not loaded"; exit 1; }; \
		echo "SKIP_BUILD=1: reusing $$img and bin/omniglass"
else
	docker build $(IMAGE_CA) $(if $(filter 1,$(SHARED_TAG)),-t omniglass:dev) -t omniglass:dev-$(BUILD_ID) --build-arg VERSION=$(BUILD_ID) --build-arg GO_VERSION=$(GO_VERSION) .
	docker build $(IMAGE_CA) --target hostbin --build-arg VERSION=$(BUILD_ID) --build-arg GO_VERSION=$(GO_VERSION) \
		--build-arg HOSTOS=$(HOST_OS) --build-arg HOSTARCH=$(HOST_ARCH) --output type=local,dest=bin .
	@echo "built omniglass:dev-$(BUILD_ID)$(if $(filter 1,$(SHARED_TAG)), (also tagged omniglass:dev)) and bin/omniglass (build $(BUILD_ID)); run a lab with ./bin/omniglass lab run"
endif

# The build CI already made, downloaded instead of built again (#3960):
# PR=<n> takes the build of that PR's current head, MAIN=1 the image main last
# published. It loads omniglass:dev-<build id> and writes bin/omniglass, then
# `make story SKIP_BUILD=1` or ./bin/omniglass lab run use them. It never builds.
fetch-build:
	@bash scripts/fetch-build.sh $(if $(PR),pr $(PR),$(if $(filter 1,$(MAIN)),main))

# The lab (#1193), the short form: build, then `./bin/omniglass lab run` in
# the foreground until Ctrl-C: the learner's lab, the corporate world at 20
# systems with the training scene, kept between runs (ADR-2863; the default is
# lab run's own). LAB_ARGS passes flags (LAB_ARGS="--fresh").
lab: all
	./bin/omniglass lab run $(LAB_ARGS)

# The lab against a real daemon (internal/lab's integration test): it comes
# up, publishes one loopback port, keeps privilege on the outpost, collects, takes
# an impairment, tears down leaving no container and no network, keeps its
# estate across a re-run, reaps a killed run, and starts over with --fresh.
# The measuring tests run the ladder's smoke size, corporate at 20 systems
# (every product seeded; #1719): the footprint and a scale measure.
# Outside make test, because it builds the image (as the demo targets do).
test-lab: all
	$(MAKE) test-lab-image LAB_BUILD=$(BUILD_ID)

# The same tests against an image already built, building nothing: LAB_BUILD
# is the build id whose omniglass:dev-<build id> image they run (test-lab
# passes the one it just built), LAB_IMAGE names another image outright, and
# with neither they run omniglass:dev. LAB_RUN narrows the tests.
LAB_RUN ?= Integration
test-lab-image:
	OMNIGLASS_LAB_TEST=1 OMNIGLASS_LAB_TEST_BUILD=$(LAB_BUILD) OMNIGLASS_LAB_IMAGE=$(LAB_IMAGE) go test -tags labintegration -count=1 -p 1 -timeout 60m -v -run '$(LAB_RUN)' ./internal/lab/ ./internal/labfootprint/

# The scale lab (#1554): a scale lab scenario at a size, one outpost per site,
# checked by scripts/scale-lab.sh (an outpost container per site, every simulated
# component at its own loopback address, the containers' memory and CPU, and
# a teardown that leaves nothing). Outside make test and CI: it builds the
# image and stands up thousands of simulated devices. SYSTEMS sets the size,
# SCENARIO the scenario, SCALE_LAB_ARGS passes lab run flags. The measurement
# ladder is 300, 1,000 and 3,000 systems (#1719), so the default is its first
# level; the learner's lab (the scene's planted faults) is the showcase, never a measurement basis.
SYSTEMS  ?= 300
SCENARIO ?= corporate
scale-lab: all
	scripts/scale-lab.sh $(SYSTEMS) $(SCENARIO) $(SCALE_LAB_ARGS)

# The scale lab's measurement (#1556): `omniglass lab measure` brings up a
# scale lab of SYSTEMS systems, measures it over a stated window and prints
# one table (rows a minute, growth a day, CPU and memory per container, ingest
# lag, redeliveries, fleet view times, the retention drain), then removes the
# lab. It writes the same figures as JSON (lab-measure.json) so two runs
# compare. Diagnostic, never a gate, and outside make test and CI: it stands up
# real containers and runs for minutes. SCALE_MEASURE_ARGS passes flags
# (SCALE_MEASURE_ARGS="--window 10m --json out.json").
scale-measure: all
	./bin/omniglass lab measure --scenario $(SCENARIO) --systems $(SYSTEMS) $(SCALE_MEASURE_ARGS)

# The perf gate (#1640, ADR-1640): PERF_RUNS throwaway scale labs at SIZE (a
# rung of the ladder: 300 or 1000 corporate systems) measured one after
# another and compared with the committed baseline under
# internal/labfootprint/baseline. perf-check prints one row a figure and
# fails on any regression past it; perf-baseline rewrites the size's
# baseline from fresh runs, a reviewed change the PR states the reason
# for. Outside make test and never a required check: each run stands up a
# real scale lab for minutes. PERF_ARGS passes flags (PERF_ARGS="--image
# omniglass:mine"). It runs by hand on a test VM (ADR-1787), never in CI.
SIZE      ?= 300
PERF_RUNS ?= 3
perf-check: all
	./bin/omniglass lab perf check --size $(SIZE) --runs $(PERF_RUNS) $(PERF_ARGS)

perf-baseline: all
	./bin/omniglass lab perf baseline --size $(SIZE) --runs $(PERF_RUNS) $(PERF_ARGS)

# What the storage paths cost Postgres as the fleet grows (#3707): each path of
# internal/storage/query_cost_test.go at ITEMS/10 and ITEMS items, with every
# statement it ran, its calls, time, compile time and rows read. A PR that
# changes a query pastes the table of the path it changed into its body, outside
# a code fence. PATHS picks tests by name (PATHS=RemovedRelationship). It fails
# when a statement runs once per item with no reason given. Needs only Docker.
ITEMS ?= 5000
PATHS ?=
query-cost:
	@mkdir -p bin; QUERY_COST_ITEMS=$(ITEMS) TESTCONTAINERS_RYUK_DISABLED=true go test ./internal/storage -run 'TestQueryCost.*$(PATHS)' -count=1 -v -p 1 -parallel 1 -timeout 60m > bin/query-cost.log 2>&1; rc=$$?; \
	  sed -n 's/^        //p; /^ *--- /p; /^ok /p; /^FAIL/p; /^ *query_cost_test.go:/p' bin/query-cost.log; \
	  [ $$rc = 0 ] || echo "failed; the whole output is bin/query-cost.log"; exit $$rc

# Build the single binary with the Go toolchain (no console embedded; serves
# the build-the-console placeholder under /web), stamped with the build id and
# the evaluator hash.
build:
	h=$$(go run ./cmd/evaluatorhash) && go build -ldflags "-X main.version=$(BUILD_ID) $(EVALUATOR_HASH_X)=$$h" -o bin/omniglass ./cmd/omniglass

# Build the binary WITH the operator console embedded: run the Vite build into
# internal/webui/dist, then compile with -tags web so go:embed picks it up.
build-web: web
	h=$$(go run ./cmd/evaluatorhash) && go build -tags web -ldflags "-X main.version=$(BUILD_ID) $(EVALUATOR_HASH_X)=$$h" -o bin/omniglass ./cmd/omniglass

# Build the SPA into the embed target (internal/webui/dist).
web:
	cd web && pnpm install --frozen-lockfile && pnpm run build

# Build the container image CI publishes: the multistage Dockerfile (Vite build
# then `go build -tags web`) on a distroless base. VERSION stamps main.version;
# it defaults to the short commit sha. Override TAG/IMAGE/VERSION as needed.
IMAGE   ?= omniglass
TAG     ?= dev
VERSION ?= $(BUILD_ID)
image:
	docker build $(IMAGE_CA) -t $(IMAGE):$(TAG) --build-arg VERSION=$(VERSION) --build-arg GO_VERSION=$(GO_VERSION) .

# Regenerate the derived artifacts from the Huma API (the source of truth): the
# OpenAPI 3.1 document (server-less, into api/openapi.{json,yaml}), the cobra
# command tree (internal/cli/api_gen.go), the MCP tool catalog and its reference
# page (internal/mcp/catalog_gen.go, docs/, via mcpgen), the CLI reference page
# (from that command tree, into docs/), the protobuf telemetry wire, the typed SPA
# client (web/src/api/api.gen.ts and paths.gen.ts, via orval), and the schema facts the docs render
# storage tables from (docs/src/generated/schema.json, via erdgen). The spec is
# the seam every downstream client is generated from. Run after any API change;
# the results are committed and reviewed like code.
gen: gen-proto
	go run ./cmd/openapigen
	go run ./cmd/cligen
	go run ./cmd/mcpgen
	go run ./cmd/docsgen
	go run ./cmd/vocabgen
	go run ./cmd/erdgen
	go run ./cmd/seedgen
	go run ./cmd/writerclassgen
	go run ./cmd/correlationgen
	go run ./cmd/connectiongen
	go run ./cmd/labelgen
	go run ./cmd/exprgen
	go run ./cmd/configgen
	go run ./cmd/identitygen
	go run ./cmd/labgen
	go run ./cmd/familygen
	go run ./cmd/simgen
	go run ./cmd/capacitygen
	cd web && pnpm install --frozen-lockfile && pnpm run gen:api

# Run make gen twice and require the second run to leave the tree byte-identical
# to the first (#1492): a generator that leaks map order, a timestamp or any
# other run-to-run noise fails here instead of churning every PR that regenerates.
# The snapshot is the whole working tree (tracked changes plus untracked files).
# CI makes the same comparison across machines: gen-drift's make gen is a second
# run held byte-identical to the author's committed first; this is the local,
# whole-tree form of it.
TREE_SNAPSHOT = { git diff --binary HEAD; git ls-files -z -o --exclude-standard | xargs -0 -r sha256sum; }
GEN_SNAPSHOT  = $(shell git rev-parse --git-dir)/gen-twice
gen-twice:
	$(MAKE) gen
	@$(TREE_SNAPSHOT) > $(GEN_SNAPSHOT).first
	$(MAKE) gen
	@$(TREE_SNAPSHOT) > $(GEN_SNAPSHOT).second
	@diff $(GEN_SNAPSHOT).first $(GEN_SNAPSHOT).second | head -40; \
	cmp -s $(GEN_SNAPSHOT).first $(GEN_SNAPSHOT).second; status=$$?; rm -f $(GEN_SNAPSHOT).first $(GEN_SNAPSHOT).second; \
	if [ $$status -ne 0 ]; then echo 'make gen is not deterministic: the second run changed the tree (diff above)' >&2; exit 1; fi

# Regenerate the protobuf telemetry wire (proto/og/v1/telemetry.pb.go) from its
# .proto source. protoc 34.1 must be on PATH and protoc-gen-go v1.36.11 installed
# (go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11). The
# TelemetryBatch is a NATS message, not a gRPC service, so no protoc-gen-go-grpc.
# Output is committed and reviewed like code; keep protoc + plugin pinned so the
# bytes are stable (.github/workflows/gen-drift.yml pins the same versions).
gen-proto:
	PATH="$(shell go env GOPATH)/bin:$$PATH" protoc --go_out=. --go_opt=paths=source_relative proto/og/v1/telemetry.proto

# Regenerate just the typed SPA client from the committed OpenAPI. Requires node.
gen-web:
	go run ./cmd/openapigen
	cd web && pnpm install --frozen-lockfile && pnpm run gen:api

# Renumber a decision (#1095, #1108). A decision takes the number of the issue it
# was decided under, so two PRs clash only when both add a second decision to one
# issue (both take ADR-NNNN.2); the decisions lint names both files. On the
# branch that lands second, this renames docs/src/content/decisions/adr-FROM-*.md
# and rewrites every ADR-FROM mention and link to its page (docs, code comments,
# skills). Before merging main: make adr-renumber FROM=NNNN.2 TO=NNNN.3. Once
# both decisions are in the tree (after the merge, or on main): add
# FILE=adr-NNNN.2-<slug>.md, and only the lines the commits after SINCE
# (default origin/main) wrote are rewritten.
adr-renumber:
	@test -n "$(FROM)" && test -n "$(TO)" || { echo "usage: make adr-renumber FROM=NNNN.2 TO=NNNN.3 [FILE=adr-NNNN.2-<slug>.md [SINCE=<rev>]]"; exit 2; }
	go run ./cmd/adrrenumber -from $(FROM) -to $(TO) -file "$(FILE)" -since "$(SINCE)"

# Create a schema migration (#1246): dbmate new stamps the current UTC time as
# the version, so it sorts after every migration already on main instead of
# being picked by hand. NAME is snake_case, what the change does; the file lands
# in db/migrations/ holding the empty up and down sections. The dbmate is the one
# go.mod pins, run by version (first run builds it, about a minute).
DBMATE_VERSION = $(shell go list -m -f '{{.Version}}' github.com/amacneil/dbmate/v2)
migration:
	@echo "$(NAME)" | grep -Eq '^[a-z0-9]+(_[a-z0-9]+)*$$' || { echo "usage: make migration NAME=<snake_case_name>"; exit 2; }
	go run github.com/amacneil/dbmate/v2@$(DBMATE_VERSION) --migrations-dir db/migrations new $(NAME)

# The migration version rules a branch is held to before it merges (#1246): no
# two files share a version, and every migration the branch adds is newer than
# the newest on BASE and no later than the clock, and no migration BASE already
# has is edited, renamed or deleted (#3698). CI runs the same check on every
# PR (.github/workflows/migrations.yml); make test holds uniqueness alone, since
# the rest needs a base. Fetch first: git fetch origin main.
BASE ?= origin/main
migration-check:
	go run ./cmd/migrationcheck -base $(BASE)

# The one pre-push gate (#2231): what the PR's required checks run, run here
# first, in the order that fails fastest on what agents miss most. On Nov 19
# four agent pushes went red on exactly these: gen drift, the storage and rest
# test shards, a docslint test and the docs build.
#   1. make gen, then the tree must be as it was (gen-drift.yml)
#   2. make test (test.yml's shards, web and netadmin)
#   3. the docs site builds (docs-build.yml)
#   4. added migrations are newer than BASE (migrations.yml)
#   5. an agent's branch leaves main's agent config alone (scripts/agent-sync.sh;
#      a gate only when AGENT_RUN=1)
# e2e and the image smokes stay CI-only: they build the lab and take minutes.
# scripts/preflight_test.go fails if a step here and its check drift apart.
# Needs Docker (make test and gen's erdgen use testcontainers) and BASE fetched:
# git fetch origin main.
#
# Which steps run is not decided here (#2629): the changed files go through
# scripts/ci-changes.sh, the rule CI's changes job uses, and a step runs when its
# area is true (gen, web, go, docs). The guard runs always. A path no area claims
# runs everything, as in CI. scripts/preflight_test.go holds each step to its area.
PREFLIGHT_AREAS = $(shell { git diff --name-only $$(git merge-base $(BASE) HEAD); git ls-files --others --exclude-standard; } | sort -u | bash scripts/ci-changes.sh)
preflight:
	bash scripts/check-go-pin.sh
	bash scripts/check-node-pin.sh
	@echo 'preflight areas (scripts/ci-changes.sh): $(PREFLIGHT_AREAS)'
	$(if $(filter gen=true,$(PREFLIGHT_AREAS)),$(MAKE) preflight-gen)
	$(if $(filter web=true,$(PREFLIGHT_AREAS)),$(MAKE) test-web)
	$(if $(filter go=true,$(PREFLIGHT_AREAS)),$(MAKE) test-go test-netadmin)
	$(if $(filter docs=true,$(PREFLIGHT_AREAS)),cd docs && pnpm install --frozen-lockfile && pnpm build)
	$(if $(filter go=true,$(PREFLIGHT_AREAS)),$(MAKE) migration-check BASE=$(BASE))
	bash scripts/agent-sync.sh guard $(BASE)

preflight-gen:
	@$(TREE_SNAPSHOT) > $(GEN_SNAPSHOT).before
	$(MAKE) gen
	@$(TREE_SNAPSHOT) > $(GEN_SNAPSHOT).after
	@cmp -s $(GEN_SNAPSHOT).before $(GEN_SNAPSHOT).after; status=$$?; \
	if [ $$status -ne 0 ]; then diff $(GEN_SNAPSHOT).before $(GEN_SNAPSHOT).after | head -40; fi; \
	rm -f $(GEN_SNAPSHOT).before $(GEN_SNAPSHOT).after; \
	if [ $$status -ne 0 ]; then echo 'preflight: make gen changed the tree (above); commit the regenerated files' >&2; exit 1; fi

# Full gate: every test, including the testcontainer-backed integration and
# end-to-end tests (real Postgres) plus the SPA (vitest). Green before commit and
# before merge.
#
# TEST_PARALLEL caps how many package test binaries run at once (go test -p). It
# bounds both concurrent linking and, because each container-backed package spins
# its own ephemeral Postgres, the number of live testcontainers. The Go default
# (GOMAXPROCS, e.g. 16) lets every container-backed package start a Postgres at
# once alongside up to that many link jobs, which saturates memory on smaller
# machines (notably WSL2).
#
# The default is 1 because 4 took this box down: four concurrent Postgres
# containers plus four link jobs exhausted the WSL2 VM's memory and killed the
# whole VM, not just the run. A gate that can take the machine with it is not a
# gate, and a serial run that finishes is worth more than a parallel one that
# has to be restarted. It is a floor, not a ceiling: a machine with the memory
# for it should raise this, and the run gets faster with no other change.
# Override per invocation: make test TEST_PARALLEL=8.
TEST_PARALLEL ?= 1
test:
	$(MAKE) test-web
	$(MAKE) test-go
	$(MAKE) test-netadmin

# Every Go package, as five shards (#1536, #3374, #3664). CI runs each shard as
# its own job so the slowest packages (internal/storage, internal/devseed,
# internal/bus and internal/evalbench, each minutes of Postgres-backed tests) do
# not queue behind everything else, and the required `test` check is the roll-up
# of those jobs; this target runs them one after another, so the local gate
# covers exactly what CI does (#214).
# The shards run serially even under make -j: TEST_PARALLEL bounds the
# containers and link jobs of one go test, and several of them at once would
# multiply it.
test-go:
	$(MAKE) test-go-storage
	$(MAKE) test-go-devseed
	$(MAKE) test-go-bus
	$(MAKE) test-go-evalbench
	$(MAKE) test-go-rest

# The named shards are packages (with any sub-packages, so a helper
# package moves with its parent); the rest is derived, never hand-listed, so a
# new package joins test-go-rest on its own. Lazily expanded (=): go list runs
# only for a target that reads it, not on every make invocation.
GO_PKGS_STORAGE = $(shell go list ./internal/storage/...)
GO_PKGS_DEVSEED = $(shell go list ./internal/devseed/...)
GO_PKGS_BUS = $(shell go list ./internal/bus/...)
GO_PKGS_EVALBENCH = $(shell go list ./internal/evalbench/...)
GO_PKGS_REST = $(filter-out $(GO_PKGS_STORAGE) $(GO_PKGS_DEVSEED) $(GO_PKGS_BUS) $(GO_PKGS_EVALBENCH),$(shell go list ./...))

# Each shard runs under cmd/gotestreport: go test -json, printed as go test
# prints it, then the 20 slowest tests and every package's wall time at the end
# of the log (the list the follow-up that makes the suite faster starts from).
# It exits with go test's status.
#
# -timeout is each package binary's ceiling, not a budget: go test's default of
# ten minutes is a wall-clock window, and internal/bus's fleet test (it seeds the
# 1,000-system corporate lab, about two minutes on a quiet machine) ran past it
# on a starved runner with every assertion still holding (#1717). A hung test is
# still caught, by its own deadline first.
#
# -count=1 makes every run fresh (#3329): a cached pass is a result from some
# earlier tree, so it cannot be the gate's evidence. test-short keeps the
# cache, since it is the fast loop.
GO_TEST_TIMEOUT ?= 30m
GO_TEST_SHARD = go run ./cmd/gotestreport -n 20 -- -count=1 -p $(TEST_PARALLEL) -timeout $(GO_TEST_TIMEOUT)

# The storage shard runs under a non-UTC zone (#2313): a path that reads the
# host's local zone, or a test that assumes UTC, fails here and not only on a
# contributor's machine. Postgres stays UTC; only the Go process's zone moves.
# A slow package can run as GO_TEST_PARTS parts on as many runners (#3374):
# part GO_TEST_PART runs every GO_TEST_PARTS-th of its tests, sorted by name
# (cmd/testpart reads go test -list, so a new test joins a part on its own),
# and part 1 also runs the shard's other packages. One part, the default, runs
# the whole shard as one go test, as make test does. CI runs internal/storage as
# three parts and internal/bus as two: each is bound by a 4-core runner's CPU,
# with its tests already parallel, so more runners is what makes it faster.
# internal/evalbench runs as two because its bench runs take real time, one
# after another (#3664).
GO_TEST_PARTS ?= 1
GO_TEST_PART ?= 1

# $(call go_pkgs_part,<packages>): this part's share of whole packages, for a
# shard that is many packages rather than one slow one (test-go-rest, the
# NET_ADMIN tier): dealt out in turn in the order given (go list's sorted order
# for the rest shard), so a new package joins a part on its own. The order is
# kept, not re-sorted. It no longer matters to the NET_ADMIN packages, which
# share one network namespace: each test cleans up after itself, and
# internal/e2e fails the run if one does not (#3381).
# With one part, every package. A second argument names a part other than
# GO_TEST_PART, so test-go-shards-check can add them all up (#4245).
go_pkgs_part = $(if $(filter 1,$(GO_TEST_PARTS)),$(1),$(shell printf '%s\n' $(1) | awk -v n=$(GO_TEST_PARTS) -v k=$(or $(2),$(GO_TEST_PART)) '(NR-1)%n==k-1'))

# The rest shard's slow packages, placed by name (#4245), because dealing in
# turn can put three of them in one part. The first, far the slowest, goes to
# part 1, and the others to part 2. The last part gets none: it cross-builds
# first. Every other package is dealt as above, so a new one still joins a part
# on its own. The shards check fails on a name here that is not in the shard.
GO_PKGS_SLOW = $(addprefix github.com/hyperscaleav/omniglass/,internal/api internal/cli sim internal/outpost internal/e2e)

# $(call go_rest_part,<part>): the rest shard's packages for one part.
go_rest_part = $(if $(filter 1,$(GO_TEST_PARTS)),$(GO_PKGS_REST),$(if $(filter 1,$(1)),$(firstword $(GO_PKGS_SLOW))) $(if $(filter 2,$(1)),$(wordlist 2,99,$(GO_PKGS_SLOW))) $(call go_pkgs_part,$(filter-out $(GO_PKGS_SLOW),$(GO_PKGS_REST)),$(1)))

# $(call go_test_parts,<env>,<split package>,<every package of the shard>)
define go_test_parts
$(if $(filter 1,$(GO_TEST_PARTS)),$(1) $(GO_TEST_SHARD) $(3),run=$$(go test -list '.*' $(2) | go run ./cmd/testpart $(GO_TEST_PART) $(GO_TEST_PARTS)) && $(1) $(GO_TEST_SHARD) -run "$$run" $(2)$(if $(and $(filter 1,$(GO_TEST_PART)),$(filter-out $(2),$(3))), && $(1) $(GO_TEST_SHARD) $(filter-out $(2),$(3))))
endef

test-go-storage: test-go-shards-check
	$(call go_test_parts,TZ=America/Denver TESTCONTAINERS_RYUK_DISABLED=true,github.com/hyperscaleav/omniglass/internal/storage,$(GO_PKGS_STORAGE))

test-go-devseed: test-go-shards-check
	TESTCONTAINERS_RYUK_DISABLED=true $(GO_TEST_SHARD) $(GO_PKGS_DEVSEED)

test-go-bus: test-go-shards-check
	$(call go_test_parts,TESTCONTAINERS_RYUK_DISABLED=true,github.com/hyperscaleav/omniglass/internal/bus,$(GO_PKGS_BUS))

test-go-evalbench: test-go-shards-check
	$(call go_test_parts,TESTCONTAINERS_RYUK_DISABLED=true,github.com/hyperscaleav/omniglass/internal/evalbench,$(GO_PKGS_EVALBENCH))

test-go-rest: test-go-shards-check $(if $(filter $(GO_TEST_PARTS),$(GO_TEST_PART)),cross-build)
	TESTCONTAINERS_RYUK_DISABLED=true $(GO_TEST_SHARD) $(call go_rest_part,$(GO_TEST_PART))

# The release builds the binary for Windows and macOS too (.goreleaser.yaml),
# which the tests, run on Linux, never compile (#4060). This compiles ./cmd/...
# for each, without cgo as the release does. The last part of test-go-rest runs
# it, so CI and make test both do, and that part gets no slow package.
CROSS_PLATFORMS ?= windows/amd64 windows/arm64 darwin/amd64 darwin/arm64
cross-build:
	@set -e; for p in $(CROSS_PLATFORMS); do \
		echo "cross-build $$p"; \
		CGO_ENABLED=0 GOOS=$${p%/*} GOARCH=$${p#*/} go build ./cmd/...; \
	done

# Fails if any package go list reports is in no shard or in two. The rest is
# derived, so this guards the day someone hand-lists it or names a shard that
# overlaps another. The rest is counted as the GO_TEST_PARTS parts it is dealt
# into, so CI, which passes its part count, also guards the split (#4245).
test-go-shards-check:
	@d=$$(mktemp -d); trap 'rm -rf $$d' EXIT; \
	go list ./... | sort > $$d/all; \
	printf '%s\n' $(GO_PKGS_STORAGE) $(GO_PKGS_DEVSEED) $(GO_PKGS_BUS) $(GO_PKGS_EVALBENCH) $(foreach k,$(shell seq $(GO_TEST_PARTS)),$(call go_rest_part,$(k))) | sort > $$d/sharded; \
	gone='$(filter-out $(GO_PKGS_REST),$(GO_PKGS_SLOW))'; \
	[ -z "$$gone" ] || { echo "in GO_PKGS_SLOW but not in the rest shard: $$gone"; exit 1; }; \
	uniq -d $$d/sharded > $$d/twice; comm -23 $$d/all $$d/sharded > $$d/none; \
	if [ -s $$d/twice ] || [ -s $$d/none ]; then \
		[ ! -s $$d/twice ] || { echo "in more than one Go test shard:"; sed 's/^/  /' $$d/twice; }; \
		[ ! -s $$d/none ] || { echo "in no Go test shard:"; sed 's/^/  /' $$d/none; }; \
		exit 1; \
	fi; \
	echo "go test shards cover all $$(wc -l < $$d/all | tr -d ' ') packages exactly once"

# The SPA typecheck + unit and theming-ban tests. Part of the local gate so
# web-only regressions (an illegible badge class, a broken page descriptor, a
# type error) are caught before merge, not just by the Go suite.
#
# typecheck runs FIRST and is a gate, not advice. vitest transpiles via esbuild
# and never typechecks, so a type error passes the suite silently: that is how
# three unresolved `node:` imports sat on main long enough to become background
# noise everybody scrolled past (#252).
test-web:
	cd web && pnpm install --frozen-lockfile && pnpm run typecheck && pnpm run test

# Fast iteration: unit/pure tests only. -short skips anything that needs a
# Postgres container or builds the binary.
test-short:
	TESTCONTAINERS_RYUK_DISABLED=true go test -short ./...

# Wall-clock benchmarks over the real Storage Gateway, at two estate sizes.
# DIAGNOSTIC, never a gate: nothing here runs in `make test` (a Go benchmark is
# inert without -bench), nothing asserts a duration, and no baseline is stored.
# The instrument that DOES gate is round-trip counting, which is an ordinary test
# (internal/storage/list_cost_test.go). Two instruments, different jobs: counting
# catches the N+1 exactly and deterministically, benchmarks catch what counting is
# blind to, a dropped index, a plan flip, a recursive CTE that stops being bounded.
#
# Run it deliberately, before and after a change that claims a performance
# effect, and COMPARE the two runs rather than reading either one alone:
#
#	make bench > /tmp/before.txt
#	# ...make the change...
#	make bench > /tmp/after.txt
#	benchstat /tmp/before.txt /tmp/after.txt
#
# benchstat is a separate install and is NOT on this box by default:
#
#	go install golang.org/x/perf/cmd/benchstat@latest
#
# -count=5 is what gives benchstat enough samples to say whether a difference is
# real; -run '^$$' keeps the tests from running alongside; -benchmem adds the
# allocation columns, which are the one part of the output the host cannot make
# noisy. Compare on an otherwise idle machine: a concurrent `make test` in
# another worktree moves these numbers more than most regressions would.
bench:
	go test -run '^$$' -bench . -benchmem -count=5 ./internal/storage/... ./internal/bus/...

# The ingest footprint (#1272): the standard workload delivered through the real
# telemetry handler over the corporate world at 20 systems, printing what one outpost batch
# costs the database (statements, rows per observation, heap and index bytes
# per row, receipt bytes, WAL bytes per observation, and the statements of one
# batch). Then the block footprint (#1528): what the compacted tier's blocks
# cost a sample at each product cadence, against #1525's figures, and a dense
# calculated series' with its raw rows' (#1534). The same
# tests run in make test and hold the counts; this target prints them and
# exits with the tests' own status.
footprint:
	@out=$$(go test ./internal/bus/ -run '^TestIngestFootprint$$' -count=1 -v 2>&1); status=$$?; \
	printf '%s\n' "$$out" | grep -E 'footprint_test.go|^ {10}[a-z]|^(ok|FAIL|---)'; \
	if [ $$status -ne 0 ]; then printf '%s\n' "$$out" | tail -40; exit $$status; fi; \
	out=$$(go test ./internal/storage/ -run '^(TestBlockFootprint|TestCalculatedBlockFootprint)$$' -count=1 -v 2>&1); status=$$?; \
	printf '%s\n' "$$out" | grep -E 'metric_block(_lineage)?_test.go|^(ok|FAIL|---)'; \
	if [ $$status -ne 0 ]; then printf '%s\n' "$$out" | tail -40; fi; exit $$status

# The lab footprint (#1277): a throwaway lab of corporate at 20 systems (the
# ladder's smoke size, every product seeded; #1719) at a cadence profile, warmed up,
# then each container's CPU (millicores) and working set (anon plus shmem),
# metric and property rows a minute, table, database and WAL growth a day, and
# the 24 h and 30 d series read latency with the server and Postgres held to
# one vCPU, as the median of N windows. Diagnostic, never a gate (ADR-0094):
# on a shared host the figures move with the neighbours. It tears the lab
# down and fails if anything it created is left. LAB_FOOTPRINT_ARGS passes
# flags (LAB_FOOTPRINT_ARGS="-cadence default -windows 7 -json out.json").
lab-footprint: all
	go run ./cmd/labfootprint $(LAB_FOOTPRINT_ARGS)

# The compression shootout (#1516): the same seeded series, with duplicate
# instants, compressed under every candidate hour-block format, pg_deltax and
# TimescaleDB, on throwaway Postgres 18 containers at each product cadence;
# bytes per sample, compression time and read latency as the median of N
# runs, every candidate held to an exact round trip; then the fit probes ask
# both extensions the retention, late-row, detach, dump and replication
# questions on a real server. It builds the two test-only extension images
# from their official releases first. Diagnostic, never a gate (ADR-0094).
# COMPRESS_BENCH_ARGS passes flags (COMPRESS_BENCH_ARGS="-runs 5 -json out.json").
compress-bench:
	docker build -q -t omniglass-compressbench-deltax:dev internal/compressbench/images/deltax
	docker build -q -t omniglass-compressbench-timescaledb:dev internal/compressbench/images/timescaledb
	go run ./cmd/compressbench $(COMPRESS_BENCH_ARGS)

# The state placement bench (#3216): what one operation costs in each home
# state can have (Postgres 18 in a throwaway container, embedded JetStream KV
# and streams at file and memory storage, R1 and a 3-node R3, a mutex-guarded
# map) at 64 B and 1 KiB, written to docs/src/generated/state-bench.json for
# the "Where state lives" page. Diagnostic, never a gate (ADR-0094), and not in
# make test; run it on a quiet host of the perf baseline's class, since the
# figures move with the neighbours. STATE_BENCH_ARGS passes flags
# (STATE_BENCH_ARGS="-iterations 2000").
state-bench:
	TESTCONTAINERS_RYUK_DISABLED=true go run ./cmd/statebench $(STATE_BENCH_ARGS)

# The evaluation bench (#3340, under #3249): each evaluation candidate
# (storage.Evaluator) on a synthetic 3,000-system fleet at the 30 s cadence,
# through the real ingest path, on the wall clock (a 600 s stream takes ten
# minutes per candidate; -clock sim is a correctness check, not a measurement).
# Writes one run's report to bin/eval-bench-run.json (-out names another), on a
# throwaway Postgres 18 container unless EVAL_BENCH_ARGS names
# "-primary-dsn postgres://... -standby-dsn postgres://...". eval-bench-merge
# puts runs into docs/src/generated/eval-bench.json and refuses two host
# classes: EVAL_BENCH_MERGE_ARGS="-host-kind VM -standby-on 'a second VM'
# single_replica=a.json,b.json wake_drops=c.json two_replicas=d.json
# capacity=f.json,g.json no_actions=h.json correctness=e.json" (no_actions is the
# one-replica run with -actions=false, to show the evaluators without the action
# rules, #3354). The standards campaign's runs (#3618) are stored slim and need
# -standards-ref, where their full reports are kept, as <git ref>:<directory>:
# "-standards-ref refs/bench/campaign-3618:bench/campaign-3618
# standards=a.json,b.json". A test rebuilds the slim copies from the full
# reports; fetch them first to run it here (CI does):
# git fetch --depth=1 origin '+refs/bench/*:refs/bench/*'. EVAL_BENCH_ARGS="-capacity-steps
# 3000,6000,12000 -candidates production -replicas 2" steps the fleet size on the
# wall clock until a size does not hold one tick (#3353). Diagnostic, never a gate (ADR-0094), not in make test.
eval-bench:
	TESTCONTAINERS_RYUK_DISABLED=true go run ./cmd/evalbench $(EVAL_BENCH_ARGS)

eval-bench-merge:
	go run ./cmd/evalbench merge $(EVAL_BENCH_MERGE_ARGS)

# The tests that need NET_ADMIN (impairments rewrite the firewall and tc of the
# network they run in) run in a container of their own, never on the host:
# NET_ADMIN, its own network namespace, and the ping sysctl the collector's
# unprivileged pinger needs. A Postgres container on a private network serves
# the full-stack test through the harness's OMNIGLASS_TEST_ADMIN_DSN. Packages
# run one at a time (-p 1): they share the one network namespace, and the
# simulator owns one firewall table and one qdisc in it. Docker is already a
# requirement of make test. Names carry the recipe shell's pid, so concurrent
# runs never share a network, and the traps stop this run's containers on every
# exit path, interrupts included (the same contract as web/e2e/lib/lab.sh);
# the test container is waited on in the background so a signal is handled at
# once rather than after the tests finish. The two module/build cache volumes
# are shared across runs on purpose.
# The image's Go is go.mod's own, so the build cache CI restores (setup-go, for
# the same version) is one this container can use; a floating tag compiled
# everything cold (#3374).
NETADMIN_IMG ?= golang:$(shell bash scripts/go-version.sh)
NETADMIN_PKGS ?= ./sim/impair/ ./sim/simoutpost/ ./internal/collection/ ./internal/outpost/ ./internal/e2e/
NETADMIN_RUN ?= Netlink|Impair|Validate|PlanFor
# Where the container keeps Go's module and build caches: named volumes by
# default, so a local run reuses them; CI passes the runner's own cache
# directories (setup-go restores them), so a fresh runner does not download
# and compile everything again (#3374).
NETADMIN_GOMOD ?= omniglass-netadmin-gomod
NETADMIN_GOCACHE ?= omniglass-netadmin-gocache
test-netadmin:
	@set -e; net=omniglass-netadmin-$$$$; pg=$$net-pg; go=$$net-go; \
	trap 'docker stop $$go $$pg >/dev/null 2>&1 || :; n=0; until docker network rm $$net >/dev/null 2>&1; do \
		n=$$((n+1)); [ $$n -lt 10 ] || { echo "network $$net could not be removed" >&2; break; }; sleep 1; done' EXIT; \
	trap 'exit 130' INT; trap 'exit 143' TERM; trap 'exit 129' HUP; \
	docker network create $$net >/dev/null; \
	docker run -d --rm --name $$pg --network $$net -e POSTGRES_PASSWORD=netadmin postgres:18 >/dev/null; \
	n=0; until docker exec $$pg pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1; do \
		n=$$((n+1)); [ $$n -lt 60 ] || { echo "postgres did not come up"; exit 1; }; sleep 1; done; \
	docker run --rm --name $$go --network $$net --cap-add NET_ADMIN --sysctl net.ipv4.ping_group_range="0 65535" \
		-v "$(CURDIR):/w" -w /w -v "$(NETADMIN_GOMOD):/go/pkg/mod" -v "$(NETADMIN_GOCACHE):/root/.cache/go-build" \
		-e GOFLAGS=-buildvcs=false -e OMNIGLASS_NETADMIN=1 -e OMNIGLASS_TEST_ADMIN_DSN="postgres://postgres:netadmin@$$pg:5432/postgres?sslmode=disable" \
		$(NETADMIN_IMG) go test -tags netadmin -p 1 -count=1 -run '$(NETADMIN_RUN)' $(call go_pkgs_part,$(NETADMIN_PKGS)) & wait $$!

# One simulator process serving a 1,000-device fleet: startup time, goroutines
# and heap while serving, and goroutines left behind after it stops.
bench-sim:
	go test -run '^$$' -bench BenchmarkServeThousandDevices -benchtime 3x ./sim/

# Browser-driven e2e of the console against the built binary (#1267): builds
# (make), brings up a throwaway lab of the empty scenario (web/e2e/lib/lab.sh)
# and drives its console with Playwright in the pinned container on the lab's
# network. Not part of make test: it builds the image and runs a lab.
test-e2e: all
	bash web/e2e/run.sh

# The demo pipeline rides the lab (#1197): each target below builds (make),
# then brings up a throwaway lab of its own with ./bin/omniglass lab run
# (web/e2e/lib/lab.sh: a project per run, nothing on a fixed host port, torn
# down with its data on every exit path) and records or probes on it. None is
# part of make test: each builds the image and runs a lab.
#
# Walkthroughs (#924): web/e2e/walkthroughs/<id>.yaml, recorded on a lab with
# a visible cursor, captions and a title card, to
# web/e2e/walkthroughs/out/<id>/ (an mp4, an animated preview.webp, poster.png,
# a still per step; gitignored). A walkthrough is a test: a step whose result
# never appears, or a recording over the budget (walkthroughlib.mjs), fails the
# run.
# make walkthroughs ID=<id> records one (ID="<a> <b>", several), listing any
# that failed in out/failed.txt. test-walkthroughs is the recorder's own test
# (the failure and budget paths).
walkthroughs: all
	bash web/e2e/walkthroughs.sh record $(ID)

test-walkthroughs: all
	bash web/e2e/walkthroughs.sh selftest

# A folder check (#4345): play every script in DIR, from anywhere on this
# machine, on fresh labs and with no video, then list the ones that failed with
# the step and its picture; exits non-zero if any did. With RELEASE=vX.Y.Z the
# labs run that release (nothing in this tree is built), and BUILD=1 builds it
# from the tag's source where the release image cannot be pulled. ID="<a> <b>"
# checks those alone. A script's layout and its lab-run line are described in
# web/e2e/walkthroughcheck.mjs.
check-walkthroughs: check-walkthroughs-deps $(if $(RELEASE),,all)
	@test -n "$(DIR)" || { echo "check-walkthroughs: give DIR=<a folder of scripts>"; exit 2; }
	bash web/e2e/walkthroughs.sh check "$(DIR)" $(if $(RELEASE),--release $(RELEASE)) $(if $(BUILD),--build) $(ID)

check-walkthroughs-deps:
	cd web && pnpm install --frozen-lockfile

# Marketing captures (#2299): the stills and loops the hyperscaleav.com Omniglass
# page plays, recorded from a corporate lab by web/e2e/marketing.sh from
# web/e2e/marketing/shots.yaml (the shot list, as data). MARKETING_DEST names the
# directory they are written to, by absolute path; it is checked before the lab
# starts. make marketing-shots MARKETING_DEST=/path/to/landing/public/images/omniglass/shots
# test-marketing-shots is the recorder's own test: each precondition fails up
# front, naming its cause.
marketing-shots: all
	bash web/e2e/marketing.sh record

test-marketing-shots: all
	bash web/e2e/marketing.sh selftest

# Demos (#1132): a demo is a recording of a feature working, by one of two
# recorders. A terminal demo is a VHS tape, scripts/demo/<id>.tape, for CLI and
# API work: VHS (pinned by digest to its own image, which bundles ttyd, ffmpeg
# and chromium) types it into a real terminal against a lab and
# renders scripts/demo/out/<id>/: a GIF (inline on the PR) and an MP4
# (scrubbable). A walkthrough (above) is the console's. make demo ID=<id>
# records one demo of either kind (ID="<a> <b>", several; no ID, every demo),
# each recorder on a lab of its own. A demo is a test: a command a tape types
# that exits non-zero, a wait that runs out, or a recording over budget
# (tapelib.mjs) fails the run. test-demos is the terminal recorder's own test.
demo: all
	bash web/e2e/demo.sh record $(ID)

# A PR's story (#3360): one short video at the top of the PR body that shows a
# reviewer what the PR does, in the console, the CLI (a walkthrough's cli step)
# or both. Write web/e2e/stories/<id>.yaml (the walkthrough format; gitignored),
# then make story ID=<id> records it on a throwaway lab to
# web/e2e/stories/out/<id>/, and make story-publish PR=<n> ID=<id> commits the
# recording and its script to the PR's evidence ref and writes its clip into the
# PR body. N=<issue> in place of PR= publishes a bug's repro video to the issue
# instead. A person records on their machine; an agent records in its own run
# (#3369). No CI job records stories. It builds only omniglass:dev-<build id>
# (SHARED_TAG=0, above), the image its lab runs, never the shared omniglass:dev.
story: all
	bash web/e2e/story.sh record $(ID)

story-publish:
	bash web/e2e/story.sh publish $(or $(N),$(PR)) $(ID)

test-demos: all
	bash web/e2e/tapes.sh selftest

# The probe (#965): bring up a lab (STACK_SCENARIO picks its fleet), drive
# every console route and replay every walkthrough at machine speed, and
# reduce what it saw (console and page errors, API failures and timings, web
# vitals, accessibility violations, walkthrough failures) to
# web/e2e/probe/out/digest.json, the one file an agent reads about the run.
probe: all
	bash web/e2e/probe.sh

# The one-stack replay as a gate (#3077): the probe, then a failure (exit 1,
# each walkthrough named) when any walkthrough failed or never finished. The
# probe alone never fails on a finding; this is the target for "every
# walkthrough passes when the others ran first on the same stack".
probe-replay: probe
	node web/e2e/replay-gate.mjs web/e2e/probe/out/digest.json

# Last-resort cleanup: force-remove every Postgres test container and its
# anonymous data volume (-v; without it each removal leaks the volume). Killed
# runs are normally reclaimed by the owner sweep every container start runs
# (internal/containerowner, #3232); this target is for unlabelled or stuck
# leftovers. Scoped by the testcontainers label AND the postgres:18 image so it
# never touches a lab's database or a running ryuk. It does not check owners, so
# it also removes a running test's container: run it deliberately, when no test
# is running.
clean-testcontainers:
	docker ps -aq --filter "label=org.testcontainers=true" --filter "ancestor=postgres:18" | xargs -r docker rm -fv

# ---- release ---------------------------------------------------------------
# Releases are cut only by merging release-please's release PR on main
# (.github/workflows/release-please.yml, ADR-2652), which tags the merge commit
# and calls the release workflow (.github/workflows/release.yml) to build the
# image and stamp its digest into the binaries (#1257); there is no local
# publish or cut target.

# Local dry build of the release matrix (all OS/arch archives + checksums), with
# no tag and no publish, to validate .goreleaser.yaml. SBOM is skipped (needs
# syft); CI runs the full path. Requires goreleaser
# (go install github.com/goreleaser/goreleaser/v2@latest).
release-snapshot:
	EVALUATOR_HASH=$$(go run ./cmd/evaluatorhash) && export EVALUATOR_HASH && goreleaser release --snapshot --clean --skip=publish,sbom

# Sync go.mod / go.sum to the actual import graph.
tidy:
	go mod tidy

# ---- console development -----------------------------------------------------
# `make dev` builds and runs nothing (#1196): the bare `make` outputs plus the
# console's dependencies, so the fast console loop is ready. That loop is
# ./bin/omniglass lab run in one terminal and `cd web && pnpm run dev` in
# another: Vite serves the console from source with hot reload and proxies
# /api to the lab at http://127.0.0.1:8080 (OMNIGLASS_LAB_URL moves it, for a
# lab on another --port).
dev: all
	cd web && pnpm install --frozen-lockfile

# Capture the docs screenshots against the real console (a throwaway lab with
# no node, #1267, and Playwright in the pinned container), writing PNGs into
# docs/public/screenshots/ from each page's `screenshots` sidecar recipe. Main runs
# this after every merge and opens the recapture PR (#2561): a PR does not commit
# re-rendered existing shots (a guard fails it), only a new shot for a new id.
docs-shots: all
	cd web && pnpm install --frozen-lockfile
	bash docs/screenshots/capture.sh

# Freshness gate for the screenshots, the visual sibling of `make gen`: recapture
# and diff the masked BASELINES only (#398/#623/#789): the nondeterministic
# regions a capture renders (v7-uuid text, seed-time stamps, strip weights) are
# masked in the baseline through each page's sidecar, so the pinned
# browser's rasters are byte-stable and a nonzero diff is a real,
# un-recaptured UI change. The clean shots the docs embed are not diffed;
# their masked regions legitimately move every capture. The comparison is
# exact, every pixel in every channel (#774); with DOCS_SHOTS_TZ it is how a
# mask is proven to hold (#1081).
# The temp dirs are repo-relative so they land inside the capture container's mount.
docs-shots-check: all
	@cd web && pnpm install --frozen-lockfile
	@tmp=.docs-shots-tmp; mkdir -p $$tmp/clean $$tmp/baseline; \
	  DOCS_SHOTS_OUT=$$tmp/clean DOCS_SHOTS_BASELINE=$$tmp/baseline bash docs/screenshots/capture.sh && \
	  node web/e2e/docs-shots-diff.mjs $$tmp/baseline docs/screenshots/baseline; \
	  rc=$$?; if [ $$rc -eq 0 ]; then rm -f $$tmp/clean/*.png $$tmp/baseline/*.png; rmdir $$tmp/clean $$tmp/baseline $$tmp 2>/dev/null || true; fi; exit $$rc

# Structural gate for the screenshots (no browser, fully deterministic): every
# `screenshots` sidecar entry has a committed PNG, every PNG is declared, and
# ids are unique. Fast enough to run on every PR (see .github/workflows/docs-shots.yml).
docs-shots-verify:
	node web/e2e/docs-shots-verify.mjs

# Gate check: a frozen install must not rewrite web/pnpm-lock.yaml, so
# package-manager version churn never lands on main (#1278, #2705).
lockfile-check:
	@cd web && pnpm install --frozen-lockfile >/dev/null 2>&1 && \
	if [ -n "$$(git status --porcelain pnpm-lock.yaml)" ]; then \
		echo "web/pnpm-lock.yaml was modified by pnpm install --frozen-lockfile. Check your pnpm version."; \
		exit 1; \
	fi; \
	echo "lockfile remains stable with pnpm install --frozen-lockfile"

# Walkthroughs in the docs (#926): copy each walkthrough a page declares in its
# `walkthroughs` sidecar recipe (manifest, per-step stills and the mp4 the embed
# plays, #939; not the animated preview, which is PR evidence only) from web/e2e/walkthroughs/out/<id>/ into
# docs/public/walkthroughs/<id>/, committed like the screenshots. Record first
# (make walkthroughs ID=<id>).
docs-walkthroughs:
	node docs/scripts/copy-walkthroughs.mjs

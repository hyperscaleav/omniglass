// Package storagetest provides the shared real-Postgres test harness. Every
// integration test runs against an ephemeral, fully isolated database: one
// container is started lazily per test binary, and each NewDB call creates a
// fresh database, so tests never share mutable state and never collide on a
// host port.
//
// Both pieces of per-binary work, the container and the template, cache their
// success and never their failure, so a transient hiccup costs the one test
// that hit it rather than every test after it.
//
// The migration chain runs once per test binary, into a template database, and
// each test's database is a CREATE DATABASE ... TEMPLATE copy of it. A copy is
// a file-level clone rather than a replay of every migration, and it carries
// schema_migrations with it, so a provisioned database is indistinguishable
// from a migrated one, including to dbmate. Isolation is unchanged: every test
// still gets its own database.
//
// The container is reclaimed by [Main], which every consuming package must run
// from its TestMain so cleanup happens in-process on normal exit. The
// testcontainers reaper (ryuk) is disabled (TESTCONTAINERS_RYUK_DISABLED=true);
// it is only a hard-kill backstop on boxes where the network overhead of
// starting it reliably (or at all) is too high, notably shared CI runners.
// A hard kill skips Main, so the container carries owner labels and every
// start first sweeps this host's containers whose owner has died
// (internal/containerowner, #3232). make clean-testcontainers is the manual
// last resort; ryuk is not relied on.
// That requirement is enforced rather than documented: [NewDSN] refuses to hand
// out a database to a test binary that is not running under Main.
//
// Every database name this binary mints is scoped to its own process, so the
// OMNIGLASS_TEST_ADMIN_DSN hatch (an already-running Postgres, for environments
// with no Docker daemon) is safe with any number of test binaries sharing one
// server, at any `go test -p` (#662). See procTag.
//
// There is no in-memory double. The doctrine is: do not mock the database.
package storagetest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperscaleav/omniglass/internal/config"
	"github.com/hyperscaleav/omniglass/internal/containerowner"
	"github.com/hyperscaleav/omniglass/internal/migrate"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest/querycount"
	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// procTag scopes every database name this test binary mints to this PROCESS
// (#662). Both names were fixed or per-process-counter before: `og_template`
// outright, and `og_test_<n>` from a counter that starts at 1 in every binary.
// That is invisible on the container path, where each binary gets a Postgres of
// its own, and it makes the OMNIGLASS_TEST_ADMIN_DSN hatch (an already-running
// Postgres, for environments with no Docker daemon) unusable with more than one
// binary at a time: two of them collide on every database name, and one drops
// and rebuilds the template the other is copying from, mid-run.
//
// The pid separates binaries on one host, which is the case `go test -p N`
// produces. The random half separates runs that a pid cannot: a shared Postgres
// reached from more than one machine, and a pid reused after a crash left a
// template behind. Cheap enough to take both rather than argue about which
// failure is likelier on someone else's CI.
var procTag = newProcTag()

func newProcTag() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		// A harness cannot do anything useful about crypto/rand failing, and a
		// FIXED fallback would quietly restore the collision this exists to
		// close. The clock separates two binaries the same `go test` started.
		return fmt.Sprintf("%d_%d", os.Getpid(), time.Now().UnixNano())
	}
	return fmt.Sprintf("%d_%s", os.Getpid(), hex.EncodeToString(b[:]))
}

// templateNameFor and testDBNameFor are the two names this binary mints, as
// functions of the tag so the collision they exist to prevent is testable
// without two processes.
func templateNameFor(tag string) string { return "og_tmpl_" + tag }

func testDBNameFor(tag string, n int64) string { return fmt.Sprintf("og_test_%s_%d", tag, n) }

// templateName is the database the migration chain is applied to once per test
// binary. Every test database is a copy of it.
var templateName = templateNameFor(procTag)

var (
	ctr       *tcpostgres.PostgresContainer // shared container, terminated by Main
	adminDSN  string                        // DSN to the container's default db, for CREATE DATABASE
	dbCounter atomic.Int64

	containerMu    sync.Mutex
	containerReady bool

	templateMu    sync.Mutex
	templateReady bool

	// mainRan records that this test binary is running under Main, the only
	// thing that reclaims the shared container in-process. Set before m.Run, so
	// every test goroutine it spawns observes it; atomic anyway, because a
	// harness that is itself racy is worse than no harness.
	mainRan atomic.Bool
)

// reclaimGuard refuses to provision a database for a test binary that is not
// running under [Main].
//
// Main is the only thing that terminates the shared container on normal exit,
// and the testcontainers reaper is disabled (TESTCONTAINERS_RYUK_DISABLED=true)
// to avoid transient startup failures on boxes where network overhead is high.
// A consuming package that forgets its TestMain leaks a Postgres for the life
// of the machine. The package comment has said so since the harness was
// written, and three packages had drifted off it by the time anyone counted the
// strays: a doc comment is not a mechanism.
//
// The check sits exactly on the defect. The call that would otherwise start an
// unreclaimed container is the call that fails, inside the offending package,
// with the fix in the message.
func reclaimGuard() error {
	if mainRan.Load() {
		return nil
	}
	return errors.New("storagetest: this package uses the Postgres harness but does not run its tests " +
		"under storagetest.Main, so the container it starts would never be reclaimed. " +
		"Add a TestMain to the package:\n\n" +
		"\tfunc TestMain(m *testing.M) { os.Exit(storagetest.Main(m)) }")
}

// runPostgres is the harness's one call to Docker. It is a var so the harness's
// own tests can drive the failure shapes real Docker will not produce on
// demand, above all a start that hands back a container ALONGSIDE an error,
// which is the shape that leaks. Everything else, in every consuming package,
// gets runPostgresContainer.
var runPostgres = runPostgresContainer

func runPostgresContainer(ctx context.Context) (*tcpostgres.PostgresContainer, error) {
	// The module's own default command (fsync=off) plus connection headroom:
	// a package's parallel tests share this one container, each with a pool
	// of its own, and the stock 100 is a ceiling a wide -parallel can hit.
	return runPostgresWith(ctx, readyLogged(), "postgres", "-c", "fsync=off", "-c", "max_connections=400")
}

// readyLogged waits for the line Postgres logs when it is up, the second time:
// the image starts it once to set the database up.
func readyLogged() wait.Strategy {
	return wait.ForLog("database system is ready to accept connections").WithOccurrence(2)
}

// runPostgresWith starts a Postgres with the command given, up when ready says.
func runPostgresWith(ctx context.Context, ready wait.Strategy, cmd ...string) (*tcpostgres.PostgresContainer, error) {
	return tcpostgres.Run(ctx, "postgres:18",
		testcontainers.WithCmd(cmd...),
		// Owner labels let the next start reclaim this container if this
		// binary is killed before Main can (#3232).
		containerowner.WithOwner(),
		tcpostgres.WithDatabase("postgres"),
		tcpostgres.WithUsername("omniglass"),
		tcpostgres.WithPassword("omniglass"),
		testcontainers.WithWaitStrategyAndDeadline(60*time.Second, ready),
	)
}

// startAttempts bounds how many times a start that lost a host-port race is run.
const startAttempts = 4

// isPortCollision reports whether a container start failed because the host
// port Docker picked was taken before the daemon could bind it (rootless Docker
// on a busy host). It is the retry decision, kept pure so it is unit-testable.
func isPortCollision(err error) bool {
	return err != nil && strings.Contains(err.Error(), "address already in use")
}

// RunWithPortRetry runs a container start, and runs it again (up to
// startAttempts in all) while it fails on a host-port collision, terminating the
// failed attempt's container each time. Any other error, or success, returns at
// once. Other packages that call postgres.Run directly wrap it in this.
func RunWithPortRetry(ctx context.Context, run func(context.Context) (*tcpostgres.PostgresContainer, error)) (*tcpostgres.PostgresContainer, error) {
	var c *tcpostgres.PostgresContainer
	var err error
	for attempt := 1; attempt <= startAttempts; attempt++ {
		c, err = run(ctx)
		if err == nil || !isPortCollision(err) || attempt == startAttempts {
			return c, err
		}
		_ = testcontainers.TerminateContainer(c)
	}
	return c, err
}

// startContainer starts one ephemeral Postgres container and returns it with
// the admin DSN to its default database. It is the capability primitive behind
// the shared harness: the single place that talks to Docker, isolated so the
// start-and-terminate lifecycle is directly testable.
//
// On any error it returns a nil container, having reclaimed whatever it was
// handed. That is a contract its callers depend on, not a detail.
func startContainer(ctx context.Context) (*tcpostgres.PostgresContainer, string, error) {
	// Main never runs for a binary that was SIGKILLed, so its container
	// outlives it. Reclaim any such leftovers on this host before adding one.
	containerowner.SweepLogged(ctx)
	c, err := RunWithPortRetry(ctx, runPostgres)
	if err != nil {
		// testcontainers returns the container alongside the error when the
		// create succeeded and the start or the wait strategy did not, so the
		// caller can read its logs. Dropping it here leaks a live Postgres, and
		// since a failed start is retried rather than cached, it would leak one
		// per attempt. TerminateContainer is nil-safe, so this covers both shapes.
		_ = testcontainers.TerminateContainer(c)
		return nil, "", err
	}
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = testcontainers.TerminateContainer(c)
		return nil, "", err
	}
	return c, dsn, nil
}

// ensureContainer starts the shared container once per test binary, returning
// the error rather than storing it.
//
// Success is cached; failure deliberately is not, for exactly the reason
// [ensureTemplate] caches only success. A sync.Once here remembered a transient
// start failure for the life of the binary and replayed it into every later
// caller, so one hiccup on a box where the container is known to flap failed
// every remaining test in the package rather than the one that hit it. Worse
// than the cost, it buried the diagnostic under hundreds of identical cached
// errors. Returning the error lets the next test retry. The mutex serializes
// the start so two callers cannot race two containers into existence, which
// would leak whichever one lost.
func ensureContainer() error {
	containerMu.Lock()
	defer containerMu.Unlock()
	if containerReady {
		return nil
	}
	// Escape hatch for environments without a Docker daemon (some CI runners,
	// sandboxes): OMNIGLASS_TEST_ADMIN_DSN points the harness at an already
	// running Postgres (its default/admin database), and NewDSN creates and
	// migrates a fresh, isolated database per test on it exactly as it does on
	// the container. Unset (the default), the harness starts an ephemeral
	// testcontainer, so nothing changes for a normal `make test` with Docker.
	if dsn := config.Get("OMNIGLASS_TEST_ADMIN_DSN"); dsn != "" {
		adminDSN = dsn
		containerReady = true
		return nil
	}
	os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	c, dsn, err := startContainer(context.Background())
	if err != nil {
		// Nothing is recorded on this path, which is what makes the retry safe:
		// startContainer reclaims whatever it was handed before returning an
		// error, so there is no half-started container for ctr to point at.
		return err
	}
	ctr, adminDSN = c, dsn
	containerReady = true
	return nil
}

// ensureTemplate starts the container and builds the template database once per
// test binary, returning the error rather than storing it.
//
// Success is cached; failure deliberately is not, the same rule
// [ensureContainer] follows. A sync.Once here would remember a transient
// failure forever and fail every remaining test in the binary from it, turning
// a one-test blip into a whole-binary wipeout. Before the template existed each
// test connected and migrated on its own, so a hiccup cost exactly one test;
// retrying on the next call keeps that blast radius. The mutex serializes the
// build so t.Parallel tests cannot race two of them.
func ensureTemplate() error {
	templateMu.Lock()
	defer templateMu.Unlock()
	if templateReady {
		return nil
	}
	if err := ensureContainer(); err != nil {
		return fmt.Errorf("start postgres container: %w", err)
	}
	if err := buildTemplate(context.Background()); err != nil {
		return fmt.Errorf("build template database: %w", err)
	}
	templateReady = true
	return nil
}

// buildTemplate applies the whole migration chain to the template database and
// then seals it. It is the single expensive step of the harness, paid once per
// test binary instead of once per test.
func buildTemplate(ctx context.Context) error {
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("admin connect: %w", err)
	}
	// Two ways a template can already be here, both handled by recreating it
	// rather than reusing it. The OMNIGLASS_TEST_ADMIN_DSN escape hatch points
	// the harness at a long-lived Postgres, where a template from an earlier run
	// survives and may carry a different migration set. And because a failed
	// build is retried by the next test rather than cached, this can be a second
	// attempt over a template the first one left half-built, migrated but
	// unsealed, or fully sealed. A stale or partial template is a wrong schema
	// for every test in the binary, so the only safe move is to start over.
	if err := dropTemplate(ctx, admin, templateName); err != nil {
		_ = admin.Close(ctx)
		return err
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{templateName}.Sanitize()); err != nil {
		_ = admin.Close(ctx)
		return fmt.Errorf("create template %s: %w", templateName, err)
	}
	if err := admin.Close(ctx); err != nil {
		return fmt.Errorf("close admin connection: %w", err)
	}

	if err := migrate.Run(withDBName(adminDSN, templateName)); err != nil {
		return fmt.Errorf("migrate template %s: %w", templateName, err)
	}
	if err := rollDSN(ctx, withDBName(adminDSN, templateName)); err != nil {
		return fmt.Errorf("roll template %s: %w", templateName, err)
	}
	return sealDatabase(ctx, templateName)
}

// rollDSN rolls the metric days of the database at dsn as a server's boot does
// (#1567). The migration makes today and the days ahead of the moment it runs;
// the roll adds yesterday, so a test that plants a row straight into metric
// an hour back (no on-demand day, as a gateway write has) still finds its day
// when the database was made minutes after a UTC midnight. Every database a
// test gets is rolled: the template, and each Postgres a test migrates itself.
func rollDSN(ctx context.Context, dsn string) error {
	gw, err := storage.NewPG(ctx, dsn)
	if err != nil {
		return fmt.Errorf("open database to roll: %w", err)
	}
	defer gw.Close()
	if _, err := gw.EnsureMetricPartitions(ctx); err != nil {
		return fmt.Errorf("roll metric days: %w", err)
	}
	return nil
}

// sealDatabase closes a template database (the base template, or a derived one,
// see [NewDSNFrom]) to connections so copying from it can never
// race one. internal/migrate builds a dbmate.DB it never explicitly closes, so
// the harness cannot assume dbmate left no session behind: it terminates
// whatever is still attached and then refuses connections outright. With
// allow_connections false the template cannot be connected to at all, which is
// what makes CREATE DATABASE ... TEMPLATE deterministic. Retrying on "source
// database is being accessed by other users" would only turn a deterministic
// failure into an intermittent one.
func sealDatabase(ctx context.Context, name string) error {
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("admin connect: %w", err)
	}
	defer func() { _ = admin.Close(ctx) }()

	if _, err := admin.Exec(ctx,
		`select pg_terminate_backend(pid) from pg_stat_activity
		  where datname = $1 and pid <> pg_backend_pid()`, name); err != nil {
		return fmt.Errorf("terminate backends on %s: %w", name, err)
	}
	if _, err := admin.Exec(ctx, "alter database "+pgx.Identifier{name}.Sanitize()+
		" with is_template = true allow_connections = false"); err != nil {
		return fmt.Errorf("seal template %s: %w", name, err)
	}
	return nil
}

// dropTemplate removes ONE named template database, if it is there. Postgres
// refuses to drop a database while its template flag is set, and a sealed
// template cannot be connected to at all, so the seal is undone first. ALTER
// DATABASE does not require a connection to its target, which is what makes a
// sealed template droppable.
//
// It takes the name rather than reading templateName so that "only the template
// THIS binary built" is a property of the call rather than of the package state
// (#662). Nothing here may reach a name another binary minted: that is exactly
// the drop-out-from-under that made the hatch unusable at -p 4.
func dropTemplate(ctx context.Context, admin *pgx.Conn, name string) error {
	var exists bool
	if err := admin.QueryRow(ctx,
		"select exists (select 1 from pg_database where datname = $1)",
		name).Scan(&exists); err != nil {
		return fmt.Errorf("look up template %s: %w", name, err)
	}
	if !exists {
		return nil
	}
	if _, err := admin.Exec(ctx, "alter database "+pgx.Identifier{name}.Sanitize()+
		" with is_template = false allow_connections = true"); err != nil {
		return fmt.Errorf("unseal stale template %s: %w", name, err)
	}
	if _, err := admin.Exec(ctx,
		`select pg_terminate_backend(pid) from pg_stat_activity
		  where datname = $1 and pid <> pg_backend_pid()`, name); err != nil {
		return fmt.Errorf("terminate backends on stale %s: %w", name, err)
	}
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()); err != nil {
		return fmt.Errorf("drop stale template %s: %w", name, err)
	}
	return nil
}

// reclaimTemplate drops the template this binary built, and only on the
// OMNIGLASS_TEST_ADMIN_DSN hatch. On the container path there is nothing to
// reclaim: the whole Postgres goes with the container a moment later, and
// dropping a database inside a container about to be destroyed is work for its
// own sake.
//
// On the hatch the Postgres outlives the run, so a template left behind is a
// stale schema waiting for the next binary that happens to mint the same name.
// It cannot happen while the name carries this process's tag, which is the
// point, and the leftover would still be there forever.
func reclaimTemplate() error {
	if ctr != nil || !templateReady {
		return nil
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return fmt.Errorf("admin connect: %w", err)
	}
	defer func() { _ = admin.Close(ctx) }()
	// Derived templates are copies of the base, so they go first.
	for _, name := range derivedNames() {
		if err := dropTemplate(ctx, admin, name); err != nil {
			return err
		}
	}
	return dropTemplate(ctx, admin, templateName)
}

// NewStockDSN is NewDSN on a Postgres of its own with the connection and lock
// settings Postgres ships with. The shared one admits four times the
// connections, and with them four times the locks, so a write that takes a lock
// for every row of a large fleet passes there and fails on a real install. It
// starts a container and migrates it, so a test uses it only when it is
// about those limits.
func NewStockDSN(t testing.TB) string {
	t.Helper()
	dsn, _ := newOwnPostgres(t, readyLogged())
	return dsn
}

// NewMeasuredDSN is NewStockDSN on a Postgres that records what every statement
// costs (pg_stat_statements) and logs the plan of each one that takes a
// millisecond or more (auto_explain), for storagetest/querycost to read. A log
// entry opens with PlanLogPrefix.
//
// The log is a file in the container, which SQL reads (PlanLogFile), and never
// the container's output: a path can log thousands of plans, and a host whose
// Docker writes to the system journal then drops lines of every container, the
// ones other tests wait for included.
func NewMeasuredDSN(t testing.TB) string {
	t.Helper()
	dsn, _ := newOwnPostgres(t, wait.ForExec([]string{"pg_isready", "-h", "127.0.0.1", "-U", "omniglass"}),
		"-c", "shared_preload_libraries=pg_stat_statements,auto_explain",
		"-c", "pg_stat_statements.max=10000",
		"-c", "auto_explain.log_min_duration=1ms",
		"-c", "auto_explain.log_analyze=on", "-c", "auto_explain.log_timing=off",
		"-c", "auto_explain.log_verbose=on", // it names the plan's query id
		"-c", "log_line_prefix="+PlanLogPrefix,
		"-c", "logging_collector=on", "-c", "log_filename="+filepath.Base(PlanLogFile),
		"-c", "log_rotation_age=0", "-c", "log_rotation_size=0")
	return dsn
}

// PlanLogFile is a measured Postgres's log, as pg_read_file names it.
const PlanLogFile = "log/plans.log"

// PlanLogPrefix opens every line a measured Postgres logs (NewMeasuredDSN).
const PlanLogPrefix = "OGPLAN:"

// newOwnPostgres starts and migrates a Postgres for one test, with the settings
// it ships with and the extra ones given. ready says when it is up.
func newOwnPostgres(t testing.TB, ready wait.Strategy, extra ...string) (string, *tcpostgres.PostgresContainer) {
	t.Helper()
	if err := reclaimGuard(); err != nil {
		t.Fatal(err)
	}
	if testing.Short() {
		t.Skip("storage: skipped under -short (Postgres testcontainer)")
	}
	ctx := context.Background()
	os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	c, err := RunWithPortRetry(ctx, func(ctx context.Context) (*tcpostgres.PostgresContainer, error) {
		return runPostgresWith(ctx, ready, append([]string{"postgres", "-c", "fsync=off"}, extra...)...)
	})
	t.Cleanup(func() { _ = testcontainers.TerminateContainer(c) })
	if err != nil {
		t.Fatalf("start a stock postgres: %v", err)
	}
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Run(dsn); err != nil {
		t.Fatalf("migrate a stock postgres: %v", err)
	}
	if err := rollDSN(ctx, dsn); err != nil {
		t.Fatalf("roll a stock postgres: %v", err)
	}
	return dsn, c
}

// NewDSN returns the DSN of a fresh, migrated, isolated Postgres database.
// Skipped under -short. The database is a copy of the per-binary template, so
// it arrives with the full schema and the full schema_migrations history
// without replaying a single migration. It is dropped when the test finishes
// (t.Cleanup), so the disk a binary uses is bounded by the tests running at
// once rather than every test it ever ran (#1314). The drop is WITH (FORCE), so
// a connection the test left open, such as a server binary it launched against
// the raw DSN, does not keep the database alive. A failed drop is logged, not
// failed: it leaks disk, it does not make a result wrong. Use this when the test
// needs the raw DSN (e.g. to launch the server binary against it).
//
// It refuses outright if the calling package's tests are not running under
// [Main], because the container it would start would then never be reclaimed.
//
// The parameter is testing.TB rather than *testing.T so a BENCHMARK can
// provision a fleet to measure against (#651). Nothing else changes: every
// method used here (Helper, Skip, Fatal, Cleanup) is on TB, and a *testing.T
// caller compiles unchanged.
func NewDSN(t testing.TB) string {
	t.Helper()
	// Ahead of the -short skip deliberately. Reclaiming the container is a
	// property of the consuming PACKAGE, true whether or not this particular run
	// provisions anything, so `make test-short` catches a missing TestMain too
	// rather than waiting for the full gate to leak one.
	if err := reclaimGuard(); err != nil {
		t.Fatal(err)
	}
	if testing.Short() {
		t.Skip("storage: skipped under -short (Postgres testcontainer)")
	}
	if err := ensureTemplate(); err != nil {
		t.Fatal(err)
	}
	return cloneDatabase(t, templateName)
}

// cloneDatabase creates a test database as a CREATE DATABASE ... TEMPLATE copy
// of source, the base template or a derived one, and registers its drop.
func cloneDatabase(t testing.TB, source string) string {
	t.Helper()
	ctx := context.Background()

	dbName := testDBNameFor(procTag, dbCounter.Add(1))
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Fatalf("admin connect: %v", err)
	}
	_, err = admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize()+
		" TEMPLATE "+pgx.Identifier{source}.Sanitize())
	_ = admin.Close(ctx)
	if err != nil {
		t.Fatalf("create database %s from template %s: %v", dbName, source, err)
	}
	// Registered here, before the DSN is returned, so every cleanup the caller
	// adds afterwards runs BEFORE this one (last in, first out). NewDB and
	// NewCountingDB rely on that: they register gw.Close after this returns, so
	// the pool closes before the database is dropped.
	t.Cleanup(func() { dropTestDB(t, dbName) })
	return withDBName(adminDSN, dbName)
}

// dropTestDB removes one database NewDSN minted. FORCE (Postgres 13+; the
// harness pins postgres:18) terminates backends still attached to it. Any error
// is reported through t.Logf and never fails the test.
func dropTestDB(t testing.TB, name string) {
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Logf("storagetest: drop %s: admin connect: %v", name, err)
		return
	}
	defer func() { _ = admin.Close(ctx) }()
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
		t.Logf("storagetest: drop %s: %v", name, err)
	}
}

// NewDB returns a Gateway backed by a fresh, migrated, isolated database.
// Skipped under -short. The gateway is closed on test cleanup.
func NewDB(t testing.TB) storage.Gateway {
	t.Helper()
	ctx := context.Background()
	gw, err := storage.NewPG(ctx, NewDSN(t))
	if err != nil {
		t.Fatalf("storage.NewPG: %v", err)
	}
	t.Cleanup(gw.Close)
	return gw
}

// NewCountingDB returns a Gateway backed by a fresh, migrated, isolated database
// whose pool counts every statement it issues, together with the counter. This
// is the seam a round-trip assertion on a gateway READ needs: the scoped read
// paths query the pool directly (scopedList reaches for p.pool, and the exported
// List methods take a scope.Set, not a querier), so a counter wrapped around
// some argument would observe nothing at all and report a flat, fictional
// number. See [querycount] for that hazard in full; it is the reason this
// constructor exists rather than a wrapper.
//
// The counter is reset before it is returned, so the pool's own connectivity
// ping is not charged to the first measurement. Reset it again between
// measurements: it counts everything the gateway does, fixture writes included.
func NewCountingDB(t testing.TB, opts ...storage.Option) (storage.Gateway, *querycount.Counter) {
	t.Helper()
	counter := querycount.New()
	gw, err := storage.NewPG(context.Background(), NewDSN(t), append([]storage.Option{storage.WithQueryTracer(counter)}, opts...)...)
	if err != nil {
		t.Fatalf("storage.NewPG (counting): %v", err)
	}
	t.Cleanup(gw.Close)
	counter.Reset()
	return gw, counter
}

func withDBName(dsn, db string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return dsn
	}
	u.Path = "/" + db
	return u.String()
}

// Main runs a package's tests and then terminates the shared Postgres
// container, if one was started. Every package that uses this harness must
// route its tests through Main from TestMain:
//
//	func TestMain(m *testing.M) { os.Exit(storagetest.Main(m)) }
//
// This reclaims the container in-process on normal exit, independent of the
// testcontainers reaper. Main returns the exit code to pass to os.Exit.
//
// Running under Main is not advisory: it is what [NewDSN]'s reclaim guard
// checks, and a package that skips it fails on its first provision.
func Main(m *testing.M) int {
	mainRan.Store(true)
	code := m.Run()
	if err := reclaimTemplate(); err != nil {
		fmt.Fprintf(os.Stderr, "storagetest: reclaim template: %v\n", err)
	}
	if err := testcontainers.TerminateContainer(ctr); err != nil {
		fmt.Fprintf(os.Stderr, "storagetest: terminate container: %v\n", err)
	}
	return code
}

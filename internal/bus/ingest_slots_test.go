package bus

import "testing"

// The landing pool is the database pool less one connection, never under one
// and never over DefaultIngestSlots, so landings never take most of a larger
// pool from the worklist, the sweeps and the API; it is DefaultIngestSlots when
// the pool's size is not known (#3302).
func TestTheLandingPoolIsTheDatabasePoolLessOneConnectionUpToTheDefault(t *testing.T) {
	for _, c := range []struct{ dbPool, want int }{
		{0, DefaultIngestSlots},
		{-1, DefaultIngestSlots},
		{1, 1},
		{2, 1},
		{4, 3},
		{5, 4},
		{6, 4},
		{12, 4},
		{100, 4},
	} {
		if got := ingestSlots(c.dbPool); got != c.want {
			t.Errorf("ingestSlots(%d) = %d, want %d", c.dbPool, got, c.want)
		}
	}
}

// A server sizes its pool from the database pool it is given, and one with no
// pool size runs the default.
func TestAServersLandingPoolFollowsItsDatabasePool(t *testing.T) {
	for _, c := range []struct{ dbPool, want int }{{0, DefaultIngestSlots}, {2, 1}, {9, DefaultIngestSlots}} {
		srv, err := New(Config{Host: "127.0.0.1", Port: -1, DBPoolSize: c.dbPool}, fakeStore{})
		if err != nil {
			t.Fatal(err)
		}
		if got := srv.IngestSlots(); got != c.want {
			t.Errorf("database pool %d: %d landing slots, want %d", c.dbPool, got, c.want)
		}
		srv.Shutdown()
	}
}

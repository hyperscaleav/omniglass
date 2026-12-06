package bus

import "testing"

// The landing pool is the database pool less one connection, never under one,
// and DefaultIngestSlots when the pool's size is not known (#3302).
func TestTheLandingPoolIsTheDatabasePoolLessOneConnection(t *testing.T) {
	for _, c := range []struct{ dbPool, want int }{
		{0, DefaultIngestSlots},
		{-1, DefaultIngestSlots},
		{1, 1},
		{2, 1},
		{5, 4},
		{12, 11},
		{100, 99},
	} {
		if got := ingestSlots(c.dbPool); got != c.want {
			t.Errorf("ingestSlots(%d) = %d, want %d", c.dbPool, got, c.want)
		}
	}
}

// A server sizes its pool from the database pool it is given, and one with no
// pool size runs the default.
func TestAServersLandingPoolFollowsItsDatabasePool(t *testing.T) {
	for _, c := range []struct{ dbPool, want int }{{0, DefaultIngestSlots}, {2, 1}, {9, 8}} {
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

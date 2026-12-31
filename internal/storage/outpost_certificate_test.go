package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hyperscaleav/omniglass/internal/scope"
	"github.com/hyperscaleav/omniglass/internal/storage"
	"github.com/hyperscaleav/omniglass/internal/storage/storagetest"
)

// certified is an outpost whose token was used by the key it returns.
func certified(t *testing.T, gw *storage.PG, name string) (token, key string) {
	t.Helper()
	enrolledOutpost(t, gw, name)
	token, key = hashHex("secret-"+name), hashHex("key-"+name)
	if err := gw.UseEnrollmentToken(context.Background(), name, token, key); err != nil {
		t.Fatal(err)
	}
	return token, key
}

func TestATokenIsUsedByOneKeyAlone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	gw := busCAGateway(t, storagetest.NewDSN(t), 7)
	token, key := certified(t, gw, "edge-1")
	_, otherKey := certified(t, gw, "edge-2")

	holds := func(name, key string) bool {
		t.Helper()
		ok, err := gw.OutpostKeyHolds(ctx, name, key)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !holds("edge-1", key) || holds("edge-1", otherKey) || holds("edge-2", key) || holds("ghost", key) || holds("edge-1", "not hex") {
		t.Error("a key holds for an outpost that is not its own, or not for its own")
	}
	if err := gw.UseEnrollmentToken(ctx, "edge-1", token, key); err != nil {
		t.Errorf("the same key again: %v", err)
	}
	if err := gw.UseEnrollmentToken(ctx, "edge-1", token, hashHex("a thief's key")); !errors.Is(err, storage.ErrTokenUsed) {
		t.Errorf("another key: %v, want ErrTokenUsed", err)
	}
	for what, err := range map[string]error{
		"a wrong token":                gw.UseEnrollmentToken(ctx, "edge-1", hashHex("wrong"), key),
		"another outpost's":            gw.UseEnrollmentToken(ctx, "edge-2", token, key),
		"an outpost that is not there": gw.UseEnrollmentToken(ctx, "ghost", token, key),
	} {
		if !errors.Is(err, storage.ErrEnrollmentInvalid) {
			t.Errorf("%s: %v, want ErrEnrollmentInvalid", what, err)
		}
	}
	if keys, err := gw.OutpostKeys(ctx); err != nil || len(keys) != 2 || keys["edge-1"] != key || keys["edge-2"] != otherKey {
		t.Errorf("keys = %v (%v)", keys, err)
	}
}

// A new token, a deleted outpost, a disabled one and a replaced CA each end the
// certificate.
func TestWhatEndsAnOutpostsCertificate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	all := scope.Set{All: true}
	dsn := storagetest.NewDSN(t)
	gw := busCAGateway(t, dsn, 7)
	for _, c := range []struct {
		name string
		end  func(name string) error
	}{
		{"enrolled-again", func(n string) error { _, err := gw.SetEnrollmentToken(ctx, "", n, hashHex("new"), all); return err }},
		{"deleted", func(n string) error {
			return gw.DeleteOutpost(ctx, "", n, all, all, storage.Edits{Components: all, Systems: all}, storage.SecretUse{})
		}},
		{"disabled", func(n string) error {
			_, err := busCAConn(t, dsn).Exec(ctx, `update users set active = false where id = (select user_id from outpost where name = $1)`, n)
			return err
		}},
		{"ca-reset", func(string) error { _, err := gw.ResetBusCA(ctx); return err }},
	} {
		token, key := certified(t, gw, c.name)
		if err := c.end(c.name); err != nil {
			t.Fatal(err)
		}
		if ok, err := gw.OutpostKeyHolds(ctx, c.name, key); err != nil || ok {
			t.Errorf("%s: its certificate still holds (%v)", c.name, err)
		}
		keys, err := gw.OutpostKeys(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, there := keys[c.name]; there {
			t.Errorf("%s: its key is still listed", c.name)
		}
		if err := gw.UseEnrollmentToken(ctx, c.name, token, key); err == nil || strings.Contains(err.Error(), "bad key") {
			t.Errorf("%s: its old token still works (%v)", c.name, err)
		}
	}
	// The next token starts over.
	if err := gw.UseEnrollmentToken(ctx, "enrolled-again", hashHex("new"), hashHex("new-key")); !errors.Is(err, storage.ErrEnrollmentInvalid) {
		t.Errorf("a token from before the CA reset: %v", err)
	}
}

// The key a token binds is written to the audit trail, in the outpost's own
// name, so whoever used the token is on record. Using it again with the same key
// binds nothing new and writes nothing.
func TestUsingATokenIsAudited(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dsn := storagetest.NewDSN(t)
	gw := busCAGateway(t, dsn, 7)
	token, key := certified(t, gw, "edge-1")
	if err := gw.UseEnrollmentToken(ctx, "edge-1", token, key); err != nil {
		t.Fatal(err)
	}
	if err := gw.UseEnrollmentToken(ctx, "edge-1", token, hashHex("a thief's key")); !errors.Is(err, storage.ErrTokenUsed) {
		t.Fatalf("another key: %v, want ErrTokenUsed", err)
	}
	rows, err := busCAConn(t, dsn).Query(ctx, `
		select coalesce(a.actor_user_id::text, ''), a.resource_id, a.new->>'key_sha256'
		from audit_log a where a.resource = 'outpost' and a.verb = 'certify'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var userID string
	if err := busCAConn(t, dsn).QueryRow(ctx, `select user_id::text from outpost where name = 'edge-1'`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	n := 0
	for rows.Next() {
		var actor, resource, held string
		if err := rows.Scan(&actor, &resource, &held); err != nil {
			t.Fatal(err)
		}
		n++
		if actor != userID || resource != userID || held != key {
			t.Errorf("audit row: actor %q, resource %q, key %q; want %q, %q, %q", actor, resource, held, userID, userID, key)
		}
	}
	if n != 1 {
		t.Errorf("%d certify rows, want 1", n)
	}
}

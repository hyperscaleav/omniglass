package api_test

import (
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
)

// relationshipE2E is the relationship tests' fixture: a service (ucc-cloud),
// two rooms, a panel, and the custom roles the users are built from, inserted
// before the first request builds the role index.
type relationshipE2E struct {
	*staffingFixture
	ids map[string]string
}

func newRelationshipE2E(t *testing.T) *relationshipE2E {
	f := &relationshipE2E{staffingFixture: newStaffingFixture(t), ids: map[string]string{}}
	conn, err := pgx.Connect(f.ctx, f.dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	for _, r := range []string{
		`insert into role (name, official, permissions, inherits) values ('component-editor', false, '{"component:read,update"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('component-commander', false, '{"component:read","command:issue"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('room-editor', false, '{"system:read,update"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('service-mover', false, '{"component:read,update,move"}', '{}')`,
		`insert into role (name, official, permissions, inherits) values ('component-mover', false, '{"component:read,move"}', '{}')`,
	} {
		if _, err := conn.Exec(f.ctx, r); err != nil {
			t.Fatalf("insert role: %v", err)
		}
	}
	conn.Close(f.ctx)
	for _, s := range []string{"room-a", "room-b"} {
		f.c.do(f.owner, http.MethodPost, "/systems", map[string]any{"name": s}, http.StatusCreated)
		f.ids[s] = entityID(t, f.c, f.owner, "/systems", s)
	}
	for _, c := range []string{"ucc-cloud", "panel-1"} {
		f.component(c, f.display)
		f.ids[c] = entityID(t, f.c, f.owner, "/components", c)
	}
	return f
}

func (f *relationshipE2E) user(label string, grants ...grant) string {
	f.t.Helper()
	return userWithGrants(f.t, f.ctx, f.dsn, label, grants)
}

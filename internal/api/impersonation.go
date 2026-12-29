package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hyperscaleav/omniglass/internal/storage"
)

const defaultImpersonationMinutes = 30

type impersonateInput struct {
	ID   string `path:"id" doc:"The user to impersonate, addressed by its uuid, a person's username, or a machine user's name"`
	Body struct {
		Mode            string `json:"mode" enum:"view_as,act_as" doc:"view_as is read-only; act_as is full, with mutations attributed to both the real actor and the impersonated user"`
		DurationMinutes int    `json:"duration_minutes,omitempty" minimum:"1" maximum:"1440" doc:"Session lifetime in minutes (default 30, max 1440)"`
	}
}

type impersonateOutput struct {
	Body struct {
		Token     string `json:"token" doc:"The bearer token to send while impersonating; shown once"`
		Mode      string `json:"mode"`
		TargetID  string `json:"target_id"`
		ExpiresAt string `json:"expires_at"`
	}
}

// registerImpersonationRoutes wires :impersonate (mint a view-as / act-as session)
// and :stopImpersonation (end it). The middleware checks user:impersonate; the
// handler checks that one grant holds it over the whole fleet, and then the
// escalation guard (the caller must cover the target's capabilities).
func registerImpersonationRoutes(api huma.API, a *authenticator, gw storage.Gateway) {
	huma.Register(api, a.gated(huma.Operation{
		OperationID:   "impersonate-user",
		Extensions:    plaintext(),
		Method:        http.MethodPost,
		Path:          "/users/{id}:impersonate",
		DefaultStatus: http.StatusCreated,
		Summary:       "Impersonate a user (view-as or act-as)",
		Description:   "Mints a bounded, revocable token to view as (read-only) or act as (full) the target. Gated by user:impersonate, held over the whole fleet. Refused on self, on an owner target (owners are un-impersonatable by anyone), when it would grant a capability the caller lacks (the escalation guard), from within an existing impersonation, or to an agent token.",
		Errors:        []int{http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity},
	}, "user", "impersonate"), func(ctx context.Context, in *impersonateInput) (*impersonateOutput, error) {
		actor, ok := userFrom(ctx)
		if !ok {
			return nil, huma.Error401Unauthorized("unauthenticated")
		}
		// No nesting: an impersonation cannot be started from within one.
		if impersonationMode(ctx) != "" {
			return nil, huma.Error403Forbidden("cannot start impersonation while impersonating")
		}
		// One grant must carry user:impersonate over the whole fleet, in either mode
		// (#4232). Checked before the target is looked up, so the refusal is the same
		// whether or not that user exists.
		reach := a.scopeFor(ctx, "user", "impersonate")
		if !reach.All {
			return nil, huma.Error403Forbidden("starting an impersonation requires user:impersonate on an all-scope grant")
		}
		// Resolve the target (uuid or username) before the self-check, so impersonating
		// yourself by username is caught too.
		id, rerr := a.resolveUserRef(ctx, in.ID)
		if rerr != nil {
			return nil, rerr
		}
		in.ID = id
		if actor.ID == in.ID {
			return nil, huma.Error422UnprocessableEntity("cannot impersonate yourself")
		}
		target, err := gw.GetUser(ctx, in.ID, reach)
		if err != nil {
			return nil, mapUserErr(err)
		}
		// Takeover guard: an owner is un-impersonatable by anyone (including another
		// owner), and the caller's capabilities must cover the target's, so
		// impersonation can never confer a capability the caller lacks (a lesser admin
		// cannot impersonate an owner). Shared with the password reset, another
		// takeover-class action. Audit records the real actor regardless.
		switch err := a.checkTakeoverGuard(ctx, target); {
		case errors.Is(err, errOwnerTarget):
			return nil, huma.Error403Forbidden("an owner cannot be impersonated")
		case errors.Is(err, errCapabilityEscalation):
			return nil, huma.Error403Forbidden("cannot impersonate a user whose capabilities exceed yours")
		case err != nil:
			return nil, huma.Error500InternalServerError("impersonation failed")
		}
		// Scope guard for act-as: a request made while acting-as resolves its scope
		// from the TARGET, so a caller whose hold on a capability is narrower than
		// the target's would gain reach it lacks (a scope escalation). The capability
		// guard above is scope-blind (Covers flattens scope away), so a caller who
		// holds a write capability only at a narrow, or even empty, scope still passes
		// it. Close the gap by requiring the caller's ALL-SCOPE grants alone to cover
		// the target: a capability held only through a scoped grant does not count.
		// This is resource-agnostic, so it also closes escalation through non-tree
		// writes (user_grant, role) whose scoped grants resolve to an empty
		// effective scope. view-as stays cross-scope (read only, grants no authority).
		if in.Body.Mode == "act_as" {
			ok, err := a.allScopeCovers(ctx, actor, target)
			if err != nil {
				return nil, huma.Error500InternalServerError("impersonation failed")
			}
			if !ok {
				return nil, huma.Error403Forbidden("act-as requires all-scope authority over the target's capabilities; use view-as instead")
			}
		}
		mins := in.Body.DurationMinutes
		if mins == 0 {
			mins = defaultImpersonationMinutes
		}
		token, sess, err := gw.BeginImpersonation(ctx, actor.ID, target.ID, in.Body.Mode, time.Duration(mins)*time.Minute)
		if err != nil {
			if errors.Is(err, storage.ErrCannotImpersonateSelf) {
				return nil, huma.Error422UnprocessableEntity("cannot impersonate yourself")
			}
			return nil, huma.Error500InternalServerError("impersonation failed")
		}
		out := &impersonateOutput{}
		out.Body.Token = token
		out.Body.Mode = sess.Mode
		out.Body.TargetID = sess.TargetID
		out.Body.ExpiresAt = sess.ExpiresAt.Format(time.RFC3339)
		return out, nil
	})

	huma.Register(api, huma.Operation{
		OperationID:   "stop-impersonation",
		Method:        http.MethodPost,
		Path:          "/auth/me:stopImpersonation",
		DefaultStatus: http.StatusNoContent,
		Summary:       "Stop the current impersonation session",
		Description:   "Revokes the impersonation session presented by the request token, ending the view-as / act-as. Requires authentication with an impersonation token; self-scoped (ends only the session the token names).",
		Errors:        []int{http.StatusForbidden},
		Middlewares:   huma.Middlewares{a.authn},
	}, func(ctx context.Context, _ *struct{}) (*struct{}, error) {
		sid, _ := ctx.Value(impSessionCtxKey).(string)
		if sid == "" {
			return nil, huma.Error403Forbidden("not an impersonation session")
		}
		// Already ended by the time this ran is what was asked for; anything else
		// left the session live, and the caller must hear it.
		if err := gw.EndImpersonation(ctx, sid); err != nil && !errors.Is(err, storage.ErrImpersonationNotFound) {
			return nil, huma.Error500InternalServerError("stop impersonation")
		}
		return &struct{}{}, nil
	})
}

// Takeover-class actions (impersonate, reset a password) grant full access to a
// target account, so both share these guards, reported as sentinels the caller maps
// to its own 403 message.
var (
	errOwnerTarget          = errors.New("api: target is an owner and cannot be taken over")
	errCapabilityEscalation = errors.New("api: target capabilities exceed the caller's")
)

// checkTakeoverGuard refuses a takeover-class action against target when target is an
// owner (owner@all, un-takeover-able by anyone including another owner) or when the
// caller's flattened capabilities do not cover the target's (an escalation). Returns
// errOwnerTarget / errCapabilityEscalation, a wrapped role-index error, or nil.
// allScopeCovers reports whether the caller's ALL-SCOPE grants alone flatten to a
// permission set covering the target's. The scope-blind cover in checkTakeoverGuard
// is not enough for a FULL-authority takeover (act-as impersonation, password reset):
// the acting user resolves scope from the target, so a capability the caller
// holds only at a narrow scope must not become fleet-wide by taking the target over.
// A capability held only through a scoped grant does not count. view-as does not need
// this (read-only, grants no authority).
func (a *authenticator) allScopeCovers(ctx context.Context, actor, target *storage.User) (bool, error) {
	idx, err := a.roleIndex(ctx)
	if err != nil {
		return false, err
	}
	targetRoleIDs := make([]string, 0, len(target.Grants))
	for _, g := range target.Grants {
		targetRoleIDs = append(targetRoleIDs, g.Role)
	}
	return allScopePerms(ctx, idx, actor).Covers(idx.Flatten(targetRoleIDs)), nil
}

func (a *authenticator) checkTakeoverGuard(ctx context.Context, target *storage.User) error {
	for _, g := range target.Grants {
		if g.Role == "owner" && g.ScopeKind == "all" {
			return errOwnerTarget
		}
	}
	actorPerms, _ := permsFrom(ctx)
	idx, err := a.roleIndex(ctx)
	if err != nil {
		return err
	}
	targetRoleIDs := make([]string, 0, len(target.Grants))
	for _, g := range target.Grants {
		targetRoleIDs = append(targetRoleIDs, g.Role)
	}
	if !actorPerms.Covers(idx.Flatten(targetRoleIDs)) {
		return errCapabilityEscalation
	}
	return nil
}

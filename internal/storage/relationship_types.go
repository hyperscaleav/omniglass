package storage

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/hyperscaleav/omniglass/internal/relationship"
	"github.com/jackc/pgx/v5"
)

// What a relationship's type allows (#3634, Epic #3624). The type's row of the
// catalog decides: which instances it names and whether it must, its own
// columns, whether it joins a quorum group, and how many live relationships
// one upstream instance and one downstream may have. Power, connection, host
// and signal are only their rows, so one insert serves all four. Observation
// and management are on a service's records and keep inserts of their own.

// RelationshipRefusal is a relationship that cannot be made. Reason is one
// sentence for the person asking, and names nothing they may not read.
// Conflict is whether a live relationship is in the way, so the same request
// works once that one ends.
type RelationshipRefusal struct {
	Conflict bool
	Reason   string
}

func (e *RelationshipRefusal) Error() string { return "storage: relationship refused: " + e.Reason }

func refuseRelationship(format string, args ...any) error {
	return &RelationshipRefusal{Reason: fmt.Sprintf(format, args...)}
}

func conflictingRelationship(format string, args ...any) error {
	return &RelationshipRefusal{Conflict: true, Reason: fmt.Sprintf(format, args...)}
}

// What a signal carries (#3099): what flows from the upstream. It words the
// explanation of an alarm, and every one behaves the same.
const (
	SignalMedia   = "media"
	SignalAudio   = "audio"
	SignalControl = "control"
)

// QuorumGroupMax is the longest name of a quorum group, in characters; the
// tables' CHECKs hold the same.
const QuorumGroupMax = 64

// check holds a new relationship to its type's catalog row, as far as the
// request alone can say.
func (spec *RelationshipSpec) check(t relationship.Type) error {
	if t.HasExtraColumn("key") {
		if err := spec.nameRecord(); err != nil {
			return err
		}
	} else if spec.Key != "" || spec.Value != "" {
		return refuseRelationship("a %s relationship takes no key or value: they name a service's record", t.Name)
	}
	switch {
	case spec.UpstreamInstance == "" && t.UpstreamInstanceRequired:
		return refuseRelationship("a %s relationship says what on the upstream it is on (upstream_instance): %s", t.Name, anyRowOf(t.UpstreamInstances))
	case spec.DownstreamInstance != "" && len(t.DownstreamInstances) == 0:
		return refuseRelationship("a %s relationship is on nothing of the downstream: leave downstream_instance out", t.Name)
	case utf8.RuneCountInString(spec.UpstreamInstance) > RecordValueMax:
		return refuseRelationship("upstream_instance is 1 to %d characters", RecordValueMax)
	case utf8.RuneCountInString(spec.DownstreamInstance) > RecordValueMax:
		return refuseRelationship("downstream_instance is 1 to %d characters", RecordValueMax)
	case spec.Carries != "" && !t.HasExtraColumn("carries"):
		return refuseRelationship("only a signal relationship carries something: leave carries out of a %s relationship", t.Name)
	case t.HasExtraColumn("carries") && !slices.Contains([]string{SignalMedia, SignalAudio, SignalControl}, spec.Carries):
		return refuseRelationship("a %s relationship says what it carries (carries): media, audio or control", t.Name)
	case spec.QuorumGroup != "" && !t.QuorumAllowed:
		return refuseRelationship("a %s relationship joins no quorum group: leave quorum_group out", t.Name)
	case utf8.RuneCountInString(spec.QuorumGroup) > QuorumGroupMax:
		return refuseRelationship("quorum_group is 1 to %d characters", QuorumGroupMax)
	}
	return nil
}

// anyRowOf reads a type's instances as a choice of one: "an outlet, a port or
// an output".
func anyRowOf(instances []string) string {
	var out []string
	for _, noun := range relationship.RowNouns(instances) {
		article := "a "
		if strings.ContainsRune("aeiou", rune(noun[0])) {
			article = "an "
		}
		out = append(out, article+noun)
	}
	return choiceOf(out)
}

// upstreamRow is the word for a type's upstream row in a sentence: "outlet,
// port or output" for power.
func upstreamRow(t relationship.Type) string {
	return choiceOf(relationship.RowNouns(t.UpstreamInstances))
}

// choiceOf reads words as a choice: "a", "a or b", "a, b or c".
func choiceOf(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " or " + words[len(words)-1]
}

// lockRelationshipType makes the writes of one type run one after the other,
// so a check for a loop or a free place reads a settled set: people make these
// one at a time, and two made at once could otherwise each pass.
func lockRelationshipType(ctx context.Context, tx pgx.Tx, relType string) error {
	return lockAdvisory(ctx, tx, "relationship:"+relType)
}

// closesRelationshipLoop is whether the downstream is already, through live
// relationships of the type, above the upstream. The type's lock is held.
func closesRelationshipLoop(ctx context.Context, tx pgx.Tx, t relationship.Type, upID, downID string) (bool, error) {
	var loop bool
	if err := tx.QueryRow(ctx, `with recursive up(id) as (
			select upstream_component_id from `+t.Table()+` where downstream_component_id = $1 and ended_at is null
			union
			select r.upstream_component_id from `+t.Table()+` r join up on r.downstream_component_id = up.id where r.ended_at is null
		)
		select exists (select 1 from up where id = $2)`, upID, downID).Scan(&loop); err != nil {
		return false, fmt.Errorf("storage: check for a %s loop: %w", t.Name, err)
	}
	return loop, nil
}

// insertComponentRelationship writes a relationship of a type that is only its
// catalog row: one component to another, on no record. spec has passed check,
// and the ends are resolved.
func insertComponentRelationship(ctx context.Context, tx pgx.Tx, t relationship.Type, upID, downID string, spec RelationshipSpec) (string, error) {
	if upID == downID {
		return "", refuseRelationship("a %s relationship joins two different components, and this names one at both ends", t.Name)
	}
	if err := lockRelationshipType(ctx, tx, t.Name); err != nil {
		return "", err
	}
	loop, err := closesRelationshipLoop(ctx, tx, t, upID, downID)
	if err != nil {
		return "", err
	}
	if loop {
		return "", ErrRelationshipCycle
	}
	var same bool
	var onDownstream, onInstance int
	if err := tx.QueryRow(ctx, `select
			coalesce(bool_or(upstream_component_id = $1 and downstream_component_id = $2
				and upstream_instance is not distinct from nullif($3, '') and downstream_instance is not distinct from nullif($4, '')), false),
			count(*) filter (where downstream_component_id = $2),
			count(*) filter (where upstream_component_id = $1 and upstream_instance = nullif($3, ''))
		from `+t.Table()+` where ended_at is null and (upstream_component_id = $1 or downstream_component_id = $2)`,
		upID, downID, spec.UpstreamInstance, spec.DownstreamInstance).Scan(&same, &onDownstream, &onInstance); err != nil {
		return "", fmt.Errorf("storage: read the live %s relationships: %w", t.Name, err)
	}
	switch {
	case same:
		return "", sameRelationship(t, spec)
	case t.PerDownstream != nil && onDownstream >= *t.PerDownstream:
		return "", conflictingRelationship("the downstream already has a live %s relationship, and it may have %d at a time; end that one first", t.Name, *t.PerDownstream)
	case t.PerUpstreamInstance != nil && onInstance >= *t.PerUpstreamInstance:
		return "", conflictingRelationship("this %s already has a live %s relationship, and it may have %d at a time; end that one first", upstreamRow(t), t.Name, *t.PerUpstreamInstance)
	}
	cols := "upstream_component_id, downstream_component_id, upstream_instance, downstream_instance, by"
	vals := "$1, $2, nullif($3, ''), nullif($4, ''), $5"
	args := []any{upID, downID, spec.UpstreamInstance, spec.DownstreamInstance, spec.By}
	if t.HasExtraColumn("carries") {
		args = append(args, spec.Carries)
		cols, vals = cols+", carries", vals+fmt.Sprintf(", $%d", len(args))
	}
	if t.QuorumAllowed {
		args = append(args, spec.QuorumGroup)
		cols, vals = cols+", quorum_group", vals+fmt.Sprintf(", nullif($%d, '')", len(args))
	}
	var id string
	if err := tx.QueryRow(ctx, `insert into `+t.Table()+` (`+cols+`) values (`+vals+`) returning id`, args...).Scan(&id); err != nil {
		// The lock and the read above leave nothing for the index to catch. A
		// row that reached the table some other way still reads as a conflict.
		if isUniqueViolation(err) {
			return "", sameRelationship(t, spec)
		}
		return "", fmt.Errorf("storage: insert %s relationship: %w", t.Name, err)
	}
	return id, nil
}

func sameRelationship(t relationship.Type, spec RelationshipSpec) error {
	on := ""
	if spec.UpstreamInstance != "" {
		on = " on the same " + upstreamRow(t)
	}
	return conflictingRelationship("these two components already have a live %s relationship%s; end that one first", t.Name, on)
}

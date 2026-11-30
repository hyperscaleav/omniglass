package api

import (
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// removalKind is which kind of removal an operation performs (ADR-2916). The API
// has one verb for each: the standard DELETE removes, soft where the row is kept
// and hard where it is not; :undelete brings a soft-deleted resource back; and
// the custom method :purge removes a soft-deleted resource permanently.
type removalKind string

const (
	// removalSoft is a DELETE that keeps the row, marked removed (a time, a
	// state, a tombstone), so its history stays readable.
	removalSoft removalKind = "soft"
	// removalHard is a DELETE that removes the row.
	removalHard removalKind = "hard"
	// removalPurge is the :purge custom method: a soft-deleted resource removed
	// permanently.
	removalPurge removalKind = "purge"
)

// removalExtension is the OpenAPI extension that carries the declared kind.
const removalExtension = "x-removal"

// removalSentence is what each kind appends to the operation's description, so
// the API reference, the CLI help and the MCP tool text all say it, generated
// from the declaration rather than written beside it.
var removalSentence = map[removalKind]string{
	removalSoft:  "Soft delete: the row is kept, marked removed, so its history stays readable.",
	removalHard:  "Hard delete: the row is removed.",
	removalPurge: "Purge: the soft-deleted resource is removed permanently and cannot be undeleted.",
}

// removes declares the kind of removal an operation performs, at its
// registration: it stamps x-removal on the operation and appends the kind's
// sentence to its description. Every DELETE declares soft or hard and :purge
// declares purge; TestEveryRemovalFollowsTheVocabulary fails a DELETE that
// declares neither and any operation that breaks the rules. Wrap the literal:
//
//	a.gated(removes(removalHard, huma.Operation{...}), "tag", "delete")
func removes(kind removalKind, op huma.Operation) huma.Operation {
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Extensions[removalExtension] = string(kind)
	op.Description = appendSentence(op.Description, removalSentence[kind])
	return op
}

// replacedByExtension names the route that replaces a deprecated one.
const replacedByExtension = "x-replaced-by"

// deprecatedFor keeps a released route working as a deprecated alias of the one
// that replaces it (named "METHOD /path"): it marks the operation deprecated,
// stamps x-replaced-by, and says so in its description, so a client, the CLI
// help and the reference all point at the replacement.
func deprecatedFor(replacement string, op huma.Operation) huma.Operation {
	if op.Extensions == nil {
		op.Extensions = map[string]any{}
	}
	op.Deprecated = true
	op.Extensions[replacedByExtension] = replacement
	op.Description = appendSentence(op.Description, "Deprecated: use "+replacement+", which does the same; this alias stays for released clients.")
	return op
}

func appendSentence(desc, sentence string) string {
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return sentence
	}
	return desc + " " + sentence
}

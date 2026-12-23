package api

import "github.com/hyperscaleav/omniglass/internal/storage"

// What a driver's match says of a record (#3760), as the unmatched records
// and the relationships both show it.

type recordMatchBody struct {
	Outcome         string             `json:"outcome" enum:"matched,none,several,shared,disagrees,no_field,unlinked,no_location,loop,typed" doc:"What the driver's match found: matched is one, none is nothing, several is more than one, which never links, shared is one that another record of the same service also matches or is linked to, so neither links, disagrees is one that says two different values of itself, no_field is that the service said nothing the driver compares, unlinked is one that a person ended the link to, no_location is that the service has no location to match in, loop is one component that already manages the service, which it does not manage back, typed is one found only by a value that was typed, pushed, or read through an endpoint, and that nobody who may make the link by hand is known to have typed or set up the endpoint for, which waits in approvals for someone who may"`
	Line            string             `json:"line,omitempty" doc:"The driver's match line that decided, or the first one tried; on a relationship a match made, the line that made it"`
	Field           string             `json:"field,omitempty" doc:"The property that line looks things up by, as an operator reads it, such as Serial number"`
	Found           int                `json:"found" doc:"How many components or systems the line found, those the caller cannot read too. Counting stops past 20, so 21 means more than 20"`
	Candidates      []matchedThingBody `json:"candidates" doc:"Those of them the caller can read"`
	DiffersFromLink bool               `json:"differs_from_link" doc:"For a relationship, whether the match now says something else of it: another component or system, none, or more than one. Nothing moves or ends it: a person decides"`
	Reason          string             `json:"reason,omitempty" doc:"What it found, in a sentence; absent when the relationship and the match agree"`
}

type matchedThingBody struct {
	Kind  string `json:"kind" enum:"component,system" doc:"What kind of thing it is"`
	ID    string `json:"id" doc:"Its uuid, the address to navigate by"`
	Name  string `json:"name" doc:"Its name"`
	Label string `json:"label,omitempty" doc:"What an operator reads for it; absent when it has no label, and the name stands in"`
}

// recordFieldBody is one thing a service says of what a record is about.
type recordFieldBody struct {
	Key   string `json:"key" doc:"The property, such as serial-number"`
	Label string `json:"label" doc:"What an operator reads for the property, such as Serial number"`
	Value string `json:"value" doc:"What the service says it is"`
}

func toRecordMatchBody(m *storage.MatchFinding) *recordMatchBody {
	if m == nil {
		return nil
	}
	b := &recordMatchBody{Outcome: m.Outcome, Line: m.Line, Field: m.Field, Found: m.Found, DiffersFromLink: m.DiffersFromLink, Reason: m.Reason,
		Candidates: make([]matchedThingBody, 0, len(m.Candidates))}
	for _, c := range m.Candidates {
		b.Candidates = append(b.Candidates, matchedThingBody(c))
	}
	return b
}

func toRecordFieldBodies(fs []storage.RecordField) []recordFieldBody {
	out := make([]recordFieldBody, 0, len(fs))
	for _, f := range fs {
		out = append(out, recordFieldBody(f))
	}
	return out
}

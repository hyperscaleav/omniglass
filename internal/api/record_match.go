package api

import "github.com/hyperscaleav/omniglass/internal/storage"

// What a driver's match says of a record (#3760), as the unmatched records
// and the relationships both show it.

type recordMatchBody struct {
	Outcome         string             `json:"outcome" enum:"matched,none,several,shared,disagrees,no_field,unlinked,no_location,loop" doc:"What the driver's match found: matched is one (a record with no link is then pending in GET /approvals as a first_match), none is nothing, several is more than one, which never links, shared is one that another record of the same service also matches or is linked to, so neither is proposed, disagrees is one that says two different values of itself, no_field is that the service said nothing the driver compares, unlinked is one that a person ended the link to, no_location is that the service has no location to match in, loop is one component that already manages the service, which it does not manage back"`
	Line            string             `json:"line,omitempty" doc:"The driver's match line that decided, or the first one tried; on a relationship a match made by itself, as an older version did, the line that made it"`
	MatchedOn       lookedUpBody       `json:"matched_on" doc:"What that line looked up. For no_field, every field the driver compares, with no value; empty for no_location"`
	Found           int                `json:"found" doc:"How many components or systems the line found, those the caller cannot read too. Counting stops past 20, so 21 means more than 20"`
	Candidates      []matchedThingBody `json:"candidates" doc:"Those of them the caller can read"`
	DiffersFromLink bool               `json:"differs_from_link" doc:"For a relationship, whether the match now says something else of it: another component or system, none, or more than one. Nothing moves or ends it: a person decides"`
	AlsoOn          []string           `json:"also_on" doc:"For shared, the other records of the same service on the same component or system, the first five by name, those the caller can see. Only on the unmatched list, not on a relationship"`
	AlsoOnCount     int                `json:"also_on_count" doc:"How many other records those are in all"`
	AlsoOnHidden    int                `json:"also_on_hidden" doc:"How many of them are linked to something the caller cannot read, so are counted and not named"`
	Pending         bool               `json:"pending" doc:"Whether it is pending in GET /approvals"`
	Rejected        bool               `json:"rejected" doc:"Whether a person rejected it there. It is pending again when the match finds something else"`
}

// lookedUpBody is a field and its value.
type lookedUpBody struct {
	Field string `json:"field" doc:"The field, as an operator reads it, such as Serial number"`
	Value string `json:"value" doc:"Its value, such as SN4"`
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
	b := &recordMatchBody{Outcome: m.Outcome, Line: m.Line, MatchedOn: lookedUpBody(m.MatchedOn), Found: m.Found, DiffersFromLink: m.DiffersFromLink,
		AlsoOn: append([]string{}, m.AlsoOn...), AlsoOnCount: m.AlsoOnCount, AlsoOnHidden: m.AlsoOnHidden, Pending: m.Pending, Rejected: m.Rejected,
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

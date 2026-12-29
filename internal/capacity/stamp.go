package capacity

// evaluatorHash is the hash of the evaluation code this binary was built from
// (evalhash.Hash over its source tree), stamped by every build (#3620):
//
//	-ldflags "-X github.com/hyperscaleav/omniglass/internal/capacity.evaluatorHash=$(go run ./cmd/evaluatorhash)"
//
// It is empty in a binary built without the stamp (a plain go build, go test
// or go run), which the gate reads as not current: unknown is not current.
var evaluatorHash string

// BuildEvaluatorHash is the hash of the evaluation code this binary was built
// from, "" when the build did not stamp it.
func BuildEvaluatorHash() string { return evaluatorHash }

// MeasuredEvaluatorHash is the hash of the evaluation code m's runs measured:
// the one hash its source builds name. It is "" for no model, and for one
// whose runs name no hash or more than one, which no build matches.
func MeasuredEvaluatorHash(m *PhaseModel) string {
	if m == nil {
		return ""
	}
	h := ""
	for _, b := range m.Source.Builds {
		switch {
		case b.EvaluatorHash == "":
			return ""
		case h == "":
			h = b.EvaluatorHash
		case h != b.EvaluatorHash:
			return ""
		}
	}
	return h
}

// MeasuredOnBuild is whether m was measured on the evaluation code of the
// build whose stamped hash is build: both known and the same. Pure.
func MeasuredOnBuild(m *PhaseModel, build string) bool {
	measured := MeasuredEvaluatorHash(m)
	return build != "" && measured != "" && measured == build
}

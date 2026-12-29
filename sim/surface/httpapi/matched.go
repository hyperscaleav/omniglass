package httpapi

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Taken is one field a control route accepted: its text as the request sent it,
// and the value the component keeps.
type Taken struct {
	Text  string
	Value any
}

// given is a body field, or the field's default when the request left it out or
// sent an empty value.
func (f Field) given(raw any) any {
	if f.Default == nil {
		return raw
	}
	empty := false
	switch x := raw.(type) {
	case nil:
		empty = true
	case bool:
		empty = !x
	case float64:
		empty = x == 0
	case string:
		empty = x == ""
	case []any:
		empty = len(x) == 0
	case map[string]any:
		empty = len(x) == 0
	}
	if empty {
		return f.Default
	}
	return raw
}

// looked is text as the value it reads as: a whole number as a number, text
// that is JSON as that, anything else as the text.
func looked(text string) any {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	if !strings.ContainsAny(trimmed, ".eE") {
		if n, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return n
		}
	}
	var decoded any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
		return decoded
	}
	return text
}

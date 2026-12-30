package api

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/hyperscaleav/omniglass/internal/wholenumber"
)

// A field that takes any value is read as float64, and so are the rules, the
// schema checks and the console that read it later. A whole number past
// wholenumber.Limit would be stored as another one (#4420), so every operation
// refuses it here, naming the field. A typed field (an int, raw JSON) keeps its
// own reading. A new route is covered by registering.

const maxLargeNumberFields = 10

var largeNumberMessage = "too large to keep exactly: a whole number here must be from -" +
	strconv.Itoa(wholenumber.Limit) + " to " + strconv.Itoa(wholenumber.Limit)

var jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()

// refuseLargeNumbers is the OnAddOperation hook that checks every operation
// with a JSON body against the type the body is read into.
func refuseLargeNumbers(api huma.API) huma.AddOpFunc {
	return func(oapi *huma.OpenAPI, op *huma.Operation) {
		if op.RequestBody == nil || op.RequestBody.Content["application/json"] == nil {
			return
		}
		// A body with no named type is a free-form map, every value of it any.
		var body reflect.Type
		if s := op.RequestBody.Content["application/json"].Schema; s != nil && s.Ref != "" {
			body = oapi.Components.Schemas.TypeFromRef(s.Ref)
		}
		checkJSONBody(api, op, func(raw []byte) []*huma.ErrorDetail {
			var found []*huma.ErrorDetail
			for _, f := range largeNumberFields(raw, body) {
				found = append(found, &huma.ErrorDetail{Location: f, Message: largeNumberMessage})
			}
			return found
		})
	}
}

// largeNumberFields is where a JSON body read into t holds a whole number too
// large to keep, in a place that takes any value, as Huma locations in document
// order. A nil t takes any value. Nil for a body that does not parse, which is
// Huma's to refuse.
func largeNumberFields(body []byte, t reflect.Type) []string {
	if !wholenumber.MayHold(body) || !json.Valid(body) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var found, path []string
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for t != nil && t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t != nil && t.Kind() == reflect.Interface {
			t = nil
		}
		// A type that reads its own JSON (raw JSON, a time) is not an any.
		if t != nil && reflect.PointerTo(t).Implements(jsonUnmarshalerType) {
			var skip json.RawMessage
			_ = dec.Decode(&skip)
			return
		}
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch v := tok.(type) {
		case json.Number:
			if t == nil && len(found) < maxLargeNumberFields && wholenumber.TooLarge(v.String()) {
				found = append(found, "body"+strings.Join(path, ""))
			}
		case json.Delim:
			for i := 0; dec.More(); i++ {
				var elem reflect.Type
				if v == '[' {
					path = append(path, "["+strconv.Itoa(i)+"]")
					if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
						elem = t.Elem()
					}
				} else {
					k, err := dec.Token()
					if err != nil {
						return
					}
					key, _ := k.(string)
					path = append(path, "."+key)
					switch {
					case t == nil:
					case t.Kind() == reflect.Map:
						elem = t.Elem()
					case t.Kind() == reflect.Struct:
						if f, ok := jsonField(t, key); ok {
							elem = f
						} else {
							elem = reflect.TypeFor[json.RawMessage]() // unknown: Huma's to refuse
						}
					}
				}
				walk(elem)
				path = path[:len(path)-1]
			}
			_, _ = dec.Token() // the closing bracket
		}
	}
	walk(t)
	return found
}

// jsonField is the type of the field of struct t that encoding/json reads key
// into.
func jsonField(t reflect.Type, key string) (reflect.Type, bool) {
	var folded reflect.Type
	for _, f := range reflect.VisibleFields(t) {
		if !f.IsExported() || f.Anonymous {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		switch {
		case name == "-":
			continue
		case name == "":
			name = f.Name
		}
		if name == key {
			return f.Type, true
		}
		if folded == nil && strings.EqualFold(name, key) {
			folded = f.Type
		}
	}
	return folded, folded != nil
}

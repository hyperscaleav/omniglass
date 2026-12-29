package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"gopkg.in/yaml.v3"
)

// yamlBodyLimit and yamlBodyReadTimeout are what Huma gives a JSON body by
// default.
const (
	yamlBodyLimit       = 1 << 20
	yamlBodyReadTimeout = 5 * time.Second
)

// numberLengthLimit is how many characters one number may take. It keeps a
// short body from costing much more to work on than it did to send.
const numberLengthLimit = 100

// yamlContentType is the type the API reference names. The older spellings
// are read too, since tools still send them.
const yamlContentType = "application/yaml"

// bodyFormat says how a body is read by its media type alone, whole: a type
// that only ends in +json is something else, a JSON Patch for one. No type at
// all is JSON, as on every other route.
func bodyFormat(contentType string) (isYAML, ok bool) {
	mediaType, _, _ := strings.Cut(contentType, ";")
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "", "application/json":
		return false, true
	case yamlContentType, "application/x-yaml", "text/yaml", "text/x-yaml":
		return true, true
	}
	return false, false
}

// yamlToJSON turns one YAML document into JSON. Plain values are read by the
// core schema of YAML 1.2, and a date stays the text it was written as. What
// JSON cannot say is refused, and so are anchors and aliases: a short body
// that repeats one long value would be written out in full.
func yamlToJSON(in []byte) ([]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(in))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("yaml: the body is empty")
		}
		return nil, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("yaml: send one document, not several")
	}
	v, err := yamlValue(doc.Content[0])
	if err != nil {
		return nil, err
	}
	return marshalPlain(v)
}

// marshalPlain is json.Marshal without the escapes that make JSON safe inside
// HTML, which make a value longer than it was sent.
func marshalPlain(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func yamlErr(n *yaml.Node, format string, args ...any) error {
	return fmt.Errorf("yaml: line %d: %s", n.Line, fmt.Sprintf(format, args...))
}

// yamlValue is one YAML node as the value JSON gives it.
func yamlValue(n *yaml.Node) (any, error) {
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		return nil, yamlErr(n, "anchors and aliases (& and *) are not read: write the value out in each place")
	}
	switch tag := n.ShortTag(); {
	case n.Kind == yaml.MappingNode && tag == "!!map":
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			key, err := yamlKey(n.Content[i])
			if err != nil {
				return nil, err
			}
			if _, twice := out[key]; twice {
				return nil, yamlErr(n.Content[i], "the key %s is given twice", key)
			}
			if out[key], err = yamlValue(n.Content[i+1]); err != nil {
				return nil, err
			}
		}
		return out, nil
	case n.Kind == yaml.SequenceNode && tag == "!!seq":
		out := make([]any, len(n.Content))
		for i, e := range n.Content {
			var err error
			if out[i], err = yamlValue(e); err != nil {
				return nil, err
			}
		}
		return out, nil
	case n.Kind == yaml.ScalarNode:
		return yamlScalar(n)
	default:
		return nil, yamlErr(n, "the tag %s is not read", n.Tag)
	}
}

func yamlKey(n *yaml.Node) (string, error) {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!merge" {
		return "", yamlErr(n, "a merge key (<<) is not read: write the fields out")
	}
	if n.Kind != yaml.ScalarNode && n.Kind != yaml.AliasNode {
		return "", yamlErr(n, "a key is a list or a mapping, not a string")
	}
	v, err := yamlValue(n)
	if err != nil {
		return "", err
	}
	key, ok := v.(string)
	if !ok {
		return "", yamlErr(n, "the key %s is not a string: put it in quotes", n.Value)
	}
	return key, nil
}

// The numbers of the YAML 1.2 core schema.
var (
	yamlInt     = regexp.MustCompile(`^[-+]?[0-9]+$`)
	yamlBased   = regexp.MustCompile(`^0(o[0-7]+|x[0-9a-fA-F]+)$`)
	yamlDecimal = regexp.MustCompile(`^([-+]?)0*([0-9]*)(?:\.([0-9]*))?([eE][-+]?[0-9]+)?$`)
	yamlFloat   = regexp.MustCompile(`^[-+]?(\.[0-9]+|[0-9]+(\.[0-9]*)?)([eE][-+]?[0-9]+)?$`)
	yamlNoFloat = regexp.MustCompile(`^([-+]?\.(inf|Inf|INF)|\.(nan|NaN|NAN))$`)
)

func yamlScalar(n *yaml.Node) (any, error) {
	if n.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0 && n.Style&yaml.TaggedStyle == 0 {
		return n.Value, nil
	}
	v, tag, err := yamlPlain(n)
	if err != nil || n.Style&yaml.TaggedStyle == 0 {
		return v, err
	}
	switch want := n.ShortTag(); {
	case want == "!!str" || want == "!!timestamp":
		return n.Value, nil
	case want == tag || want == "!!float" && tag == "!!int":
		return v, nil
	case want == "!!int" || want == "!!float" || want == "!!bool" || want == "!!null":
		return nil, yamlErr(n, "%s is not a %s", n.Value, want)
	default:
		return nil, yamlErr(n, "the tag %s is not read", n.Tag)
	}
}

// yamlPlain reads a value written without quotes. One that is no number,
// true, false or null is text, which is how a date keeps its own spelling.
func yamlPlain(n *yaml.Node) (any, string, error) {
	switch s := n.Value; {
	case s == "" || s == "~" || s == "null" || s == "Null" || s == "NULL":
		return nil, "!!null", nil
	case s == "true" || s == "True" || s == "TRUE":
		return true, "!!bool", nil
	case s == "false" || s == "False" || s == "FALSE":
		return false, "!!bool", nil
	case yamlNoFloat.MatchString(s):
		return nil, "", yamlErr(n, "JSON has no number for %s", s)
	case !yamlFloat.MatchString(s) && !yamlBased.MatchString(s):
		return s, "!!str", nil
	case len(s) > numberLengthLimit:
		return nil, "", yamlErr(n, "a number is longer than %d characters", numberLengthLimit)
	case yamlBased.MatchString(s):
		i, _ := new(big.Int).SetString(s, 0)
		return json.Number(i.String()), "!!int", nil
	default:
		tag := "!!float"
		if yamlInt.MatchString(s) {
			tag = "!!int"
		}
		return json.Number(jsonNumber(s)), tag, nil
	}
}

// jsonNumber respells a decimal number the way JSON wants it, digit for
// digit: no plus sign, no leading zeros, a digit on each side of the point.
func jsonNumber(s string) string {
	p := yamlDecimal.FindStringSubmatch(s)
	out := strings.TrimPrefix(p[1], "+") + p[2]
	if p[2] == "" {
		out += "0"
	}
	if p[3] != "" {
		out += "." + p[3]
	}
	return out + p[4]
}

// jsonContext is a request whose body is JSON by now, whatever it was sent as.
type jsonContext struct{ humaContext }

// Unwrap lets humachi.Unwrap reach the request behind it (refuseZeroBytes).
func (c jsonContext) Unwrap() huma.Context { return c.humaContext }

func (c jsonContext) Header(name string) string {
	if strings.EqualFold(name, "Content-Type") {
		return "application/json"
	}
	return c.humaContext.Header(name)
}

// registerYAML registers an operation that takes its body as JSON or as YAML.
// YAML is turned into JSON before the body is checked, so both are held to the
// same schema and a refusal names the same field, and the answer is always
// JSON. check, when given, sees the JSON before the schema does and refuses
// the request with what it returns.
func registerYAML[I, O any](api huma.API, op huma.Operation, check func([]byte) error, handler func(context.Context, *I) (*O, error)) {
	if op.BodyReadTimeout == 0 {
		op.BodyReadTimeout = yamlBodyReadTimeout
	}
	op.RequestBody = &huma.RequestBody{Content: map[string]*huma.MediaType{}}
	op.Middlewares = append(op.Middlewares, func(ctx huma.Context, next func(huma.Context)) {
		isYAML, ok := bodyFormat(ctx.Header("Content-Type"))
		if !ok {
			_ = huma.WriteErr(api, ctx, http.StatusUnsupportedMediaType, "send the body as application/json or "+yamlContentType)
			return
		}
		_ = ctx.SetReadDeadline(time.Now().Add(op.BodyReadTimeout))
		body, err := io.ReadAll(io.LimitReader(ctx.BodyReader(), yamlBodyLimit+1))
		if err != nil {
			if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
				_ = huma.WriteErr(api, ctx, http.StatusRequestTimeout, "the request body took too long to arrive")
				return
			}
			_ = huma.WriteErr(api, ctx, http.StatusBadRequest, "read the request body")
			return
		}
		if len(body) > yamlBodyLimit {
			_ = huma.WriteErr(api, ctx, http.StatusRequestEntityTooLarge, "the request body is larger than 1 MiB")
			return
		}
		_ = ctx.SetReadDeadline(time.Time{})
		if isYAML {
			if body, err = yamlToJSON(body); err != nil {
				_ = huma.WriteErr(api, ctx, http.StatusBadRequest, "the body is not YAML this API can read", &huma.ErrorDetail{Location: "body", Message: err.Error()})
				return
			}
		}
		if check != nil {
			if err := check(body); err != nil {
				_ = huma.WriteErr(api, ctx, http.StatusUnprocessableEntity, "validation failed", err)
				return
			}
		}
		// The JSON goes back on the request itself, because refuseZeroBytes
		// reads it there.
		r, _ := humachi.Unwrap(ctx)
		r.Body = io.NopCloser(bytes.NewReader(body))
		next(jsonContext{ctx})
	})
	huma.Register(api, op, handler)
	op.RequestBody.Content[yamlContentType] = &huma.MediaType{Schema: op.RequestBody.Content["application/json"].Schema}
}

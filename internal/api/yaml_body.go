package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"gopkg.in/yaml.v3"
)

// yamlBodyLimit bounds a body read here, the same 1 MiB Huma gives a JSON
// body by default.
const yamlBodyLimit = 1 << 20

// yamlContentType is the type the API reference names. The older spellings
// are read too, since tools still send them.
const yamlContentType = "application/yaml"

func isYAML(contentType string) bool {
	switch strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0])) {
	case yamlContentType, "application/x-yaml", "text/yaml", "text/x-yaml":
		return true
	}
	return false
}

// yamlToJSON turns one YAML document into JSON. A key given twice, a key that
// is not a string, a value JSON cannot hold and a second document are all
// refused, so what is stored is what was written.
func yamlToJSON(in []byte) ([]byte, error) {
	dec := yaml.NewDecoder(bytes.NewReader(in))
	var doc any
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("yaml: the body is empty")
		}
		return nil, err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("yaml: send one document, not several")
	}
	if err := stringKeys(doc); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

// stringKeys refuses a mapping with a key that is not a string: the decoder
// reads a mapping as map[string]any only when every key is one.
func stringKeys(v any) error {
	switch v := v.(type) {
	case map[string]any:
		for _, e := range v {
			if err := stringKeys(e); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range v {
			if err := stringKeys(e); err != nil {
				return err
			}
		}
	case map[any]any:
		for k := range v {
			if _, ok := k.(string); !ok {
				return fmt.Errorf("yaml: the key %v is not a string: put it in quotes", k)
			}
		}
	}
	return nil
}

// bodyContext is a request whose body was read, and maybe rewritten as JSON,
// before the handler reads it.
type bodyContext struct {
	humaContext
	body []byte
}

func (c bodyContext) BodyReader() io.Reader { return bytes.NewReader(c.body) }

func (c bodyContext) Header(name string) string {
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
	op.RequestBody = &huma.RequestBody{Content: map[string]*huma.MediaType{}}
	op.Middlewares = append(op.Middlewares, func(ctx huma.Context, next func(huma.Context)) {
		contentType := ctx.Header("Content-Type")
		if contentType != "" && !isYAML(contentType) && !strings.HasPrefix(strings.ToLower(contentType), "application/json") {
			next(ctx) // Huma refuses a type the API does not read.
			return
		}
		body, err := io.ReadAll(io.LimitReader(ctx.BodyReader(), yamlBodyLimit+1))
		if err != nil {
			_ = huma.WriteErr(api, ctx, http.StatusBadRequest, "read the request body")
			return
		}
		if len(body) > yamlBodyLimit {
			_ = huma.WriteErr(api, ctx, http.StatusRequestEntityTooLarge, "the request body is larger than 1 MiB")
			return
		}
		if isYAML(contentType) {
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
		next(bodyContext{humaContext: ctx, body: body})
	})
	huma.Register(api, op, handler)
	op.RequestBody.Content[yamlContentType] = &huma.MediaType{Schema: op.RequestBody.Content["application/json"].Schema}
}

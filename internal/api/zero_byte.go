package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
)

// PostgreSQL text and jsonb hold no zero byte, so text carrying one reaches the
// database as a failed statement and reads as a 500 (#4188). Every operation
// that takes a JSON body refuses it here instead, naming the field. A new route
// is covered by registering.

// zeroByteEscape is the only spelling of a zero byte a valid JSON document has:
// a raw one inside a string does not parse, which Huma already refuses.
var zeroByteEscape = []byte(`\u0000`)

// keepZeroBytes is the Operation.Metadata key of a route that takes what came
// off a device: storage replaces its zero bytes and lands the rest (see
// internal/storage/nul_clean.go), so refusing here would drop good readings.
const keepZeroBytes = "omniglass-keep-zero-bytes"

// maxZeroByteFields bounds the fields one refusal names.
const maxZeroByteFields = 10

// refuseZeroBytes is the OnAddOperation hook that checks every operation with a
// JSON body. A raw body (a webhook post, any bytes) is not JSON here and is
// left alone, as is a route marked keepZeroBytes.
func refuseZeroBytes(api huma.API) huma.AddOpFunc {
	return func(_ *huma.OpenAPI, op *huma.Operation) {
		if op.RequestBody == nil || op.RequestBody.Content["application/json"] == nil || op.Metadata[keepZeroBytes] == true {
			return
		}
		checkJSONBody(api, op, func(body []byte) []*huma.ErrorDetail {
			var found []*huma.ErrorDetail
			for _, f := range zeroByteFields(body) {
				found = append(found, &huma.ErrorDetail{Location: f, Message: "text cannot hold a zero byte"})
			}
			return found
		})
	}
}

// checkJSONBody appends a middleware to op that shows check the body before
// Huma reads it, and answers 422 naming what check found. It runs after the
// operation's own middleware, so a caller that would refuse learns nothing
// about the body.
func checkJSONBody(api huma.API, op *huma.Operation, check func([]byte) []*huma.ErrorDetail) {
	limit, timeout := op.MaxBodyBytes, op.BodyReadTimeout
	op.Middlewares = append(op.Middlewares, func(ctx huma.Context, next func(huma.Context)) {
		r, _ := humachi.Unwrap(ctx)
		if timeout > 0 {
			_ = ctx.SetReadDeadline(time.Now().Add(timeout))
		}
		// One byte past the limit, and the rest left in place, so Huma
		// still answers its own 413 or read error.
		// A route with no limit (a negative one) is read whole.
		src := io.Reader(r.Body)
		if limit > 0 {
			src = io.LimitReader(src, limit+1)
		}
		head, err := io.ReadAll(src)
		rest := io.Reader(r.Body)
		if err != nil {
			rest = errReader{err}
		}
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(head), rest), r.Body}
		if err == nil && (limit <= 0 || int64(len(head)) <= limit) {
			if found := check(head); len(found) > 0 {
				errs := make([]error, len(found))
				for i, f := range found {
					errs[i] = f
				}
				_ = huma.WriteErr(api, ctx, http.StatusUnprocessableEntity,
					found[0].Location+": "+found[0].Message, errs...)
				return
			}
		}
		next(ctx)
	})
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// zeroByteFields is where a JSON body holds a zero byte, in a string value or an
// object key, as Huma locations ("body.tags.room", "body.requests[2].label"),
// in document order. Nil for a clean body, and for one that does not parse,
// which is Huma's to refuse. A body without the escape is not parsed at all.
func zeroByteFields(body []byte) []string {
	if !bytes.Contains(body, zeroByteEscape) || !json.Valid(body) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var found, path []string
	// A location is joined only when one is found, so a deeply nested body
	// costs no more than its size.
	report := func(s string) {
		if strings.ContainsRune(s, 0) && len(found) < maxZeroByteFields {
			found = append(found, strings.ReplaceAll("body"+strings.Join(path, ""), "\x00", `\u0000`))
		}
	}
	var walk func()
	walk = func() {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch v := tok.(type) {
		case string:
			report(v)
		case json.Delim:
			for i := 0; dec.More(); i++ {
				key := ""
				if v == '[' {
					path = append(path, "["+strconv.Itoa(i)+"]")
				} else {
					k, err := dec.Token()
					if err != nil {
						return
					}
					key, _ = k.(string)
					path = append(path, "."+key)
					report(key)
				}
				walk()
				path = path[:len(path)-1]
			}
			_, _ = dec.Token() // the closing bracket
		}
	}
	walk()
	return found
}

package api

import "github.com/hyperscaleav/omniglass/internal/template"

// WithTemplates serves a test's own template catalog in place of the shipped
// or the lab's, so a test can exercise a system template that fills its
// slots without one shipping (#3284). Declared in a _test.go file: it exists
// only in the test binary.
func WithTemplates(c *template.Catalog) Option { return func(o *options) { o.templates = c } }

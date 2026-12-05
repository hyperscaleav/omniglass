package labcatalog

import (
	"embed"
	"sync"

	"github.com/hyperscaleav/omniglass/internal/template"
)

// The lab's templates (ADR-3250): every template that pins or fills with a
// lab product, which on any other install could only fail. A lab offers them
// beside the shipped catalog, whose standards its variants hang off; a server
// outside lab mode offers the shipped catalog alone.

//go:embed templates/*.yaml
var templateFiles embed.FS

var (
	templatesOnce sync.Once
	templatesCat  *template.Catalog
	templatesErr  error
)

// Templates is the catalog a lab offers: the shipped templates and the lab's
// own, validated as one. A load failure is a build bug in an embedded asset
// (this package's tests load it), so it panics like template.Shipped.
func Templates() *template.Catalog {
	templatesOnce.Do(func() {
		templatesCat, templatesErr = template.ShippedWith(templateFiles, "templates")
	})
	if templatesErr != nil {
		panic("labcatalog: load the lab's templates: " + templatesErr.Error())
	}
	return templatesCat
}

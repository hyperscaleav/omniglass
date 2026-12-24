// Package labcatalog is the lab's own catalog: the fictional omniglass-lab
// vendors, their products and the drivers that collect from them (ADR-3250).
// The lab is a user of the catalog, not its author: the boot seed
// (internal/seed) ships only what every install needs, and a lab writes this
// brand universe as local rows through the Storage Gateway's operator path
// (Seed), the way an operator adds their own vendor's products.
//
// The pure readers below expose the same rows without a database, for a
// caller that plans a lab fleet before one exists (the scenario manifests,
// the lab's footprint). They hold the lab's rows only; a caller that also
// needs the shipped generics reads internal/seed beside them. A parse failure
// is a build-time bug in an embedded asset, so the readers panic rather than
// return an error, like the seed's.
package labcatalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/hyperscaleav/omniglass/internal/driver"
)

//go:embed vendors.yaml
var vendorsYAML []byte

//go:embed property_types.yaml
var propertyTypesYAML []byte

//go:embed drivers.yaml
var driversYAML []byte

//go:embed products.yaml
var productsYAML []byte

// Vendor is one lab vendor as vendors.yaml declares it.
type Vendor struct {
	Name    string `yaml:"id"`
	Label   string `yaml:"label"`
	Kind    string `yaml:"kind"`
	Website string `yaml:"website"`
	// SupportPhone is the number a component's page shows beside the vendor (#4039).
	SupportPhone string `yaml:"support_phone"`
}

// PropertyType is one lab property type as property_types.yaml declares it:
// the id a fictional service gives its records, or a value no shipped type
// covers.
type PropertyType struct {
	Name        string         `yaml:"id"`
	Label       string         `yaml:"label"`
	DataType    string         `yaml:"data_type"`
	Description string         `yaml:"description"`
	Validation  map[string]any `yaml:"validation"`
}

// Driver is one lab driver as drivers.yaml declares it: the spec is the
// declarative body, authored as YAML and stored as jsonb.
type Driver struct {
	Name    string         `yaml:"id"`
	Label   string         `yaml:"label"`
	Version string         `yaml:"version"`
	Spec    map[string]any `yaml:"spec"`
}

// ProductProperty is one line of a lab product's declared-property contract.
// Default is raw JSON, quoted in the YAML, so it lands in the jsonb column
// verbatim.
type ProductProperty struct {
	Name     string `yaml:"name"`
	Default  string `yaml:"default"`
	Required bool   `yaml:"required"`
}

// Product is one lab product as products.yaml declares it.
type Product struct {
	Name          string            `yaml:"id"`
	Label         string            `yaml:"label"`
	Vendor        string            `yaml:"vendor_id"`
	Driver        string            `yaml:"driver_id"`
	Kind          string            `yaml:"kind"`
	ComponentType string            `yaml:"component_type"`
	Properties    []ProductProperty `yaml:"properties"`
}

// Vendors returns the lab's vendors, in vendors.yaml order.
func Vendors() []Vendor {
	var doc struct {
		Vendors []Vendor `yaml:"vendors"`
	}
	mustParse("vendors.yaml", vendorsYAML, &doc)
	return doc.Vendors
}

// PropertyTypes returns the lab's property types, in property_types.yaml order.
func PropertyTypes() []PropertyType {
	var doc struct {
		PropertyTypes []PropertyType `yaml:"property_types"`
	}
	mustParse("property_types.yaml", propertyTypesYAML, &doc)
	return doc.PropertyTypes
}

// Drivers returns the lab's drivers, in drivers.yaml order.
func Drivers() []Driver {
	var doc struct {
		Drivers []Driver `yaml:"drivers"`
	}
	mustParse("drivers.yaml", driversYAML, &doc)
	return doc.Drivers
}

// ProductNames is the lab catalog's products' names, the only local
// products the lab binds the official rules to.
func ProductNames() []string {
	ps := Products()
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	return out
}

// Products returns the lab's products, in products.yaml order, each with its
// kind defaulted to device as the write defaults it.
func Products() []Product {
	var doc struct {
		Products []Product `yaml:"products"`
	}
	mustParse("products.yaml", productsYAML, &doc)
	for i := range doc.Products {
		if doc.Products[i].Kind == "" {
			doc.Products[i].Kind = "device"
		}
	}
	return doc.Products
}

func mustParse(name string, raw []byte, into any) {
	if err := yaml.Unmarshal(raw, into); err != nil {
		panic("labcatalog: parse " + name + ": " + err.Error())
	}
}

// specJSON is a driver's spec as the write stores it, nil for a stub.
func (d Driver) specJSON() ([]byte, error) {
	if len(d.Spec) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(d.Spec)
	if err != nil {
		return nil, fmt.Errorf("labcatalog: marshal driver %s spec: %w", d.Name, err)
	}
	return raw, nil
}

// DriverSpec is a lab driver's spec, parsed as the write path parses it. A
// caller that plans against a driver before any database (a scale lab plan,
// #1747) reads the same spec the lab writes.
func DriverSpec(name string) (*driver.Spec, error) {
	for _, d := range Drivers() {
		if d.Name != name {
			continue
		}
		raw, err := d.specJSON()
		if err != nil {
			return nil, err
		}
		if raw == nil {
			return nil, fmt.Errorf("labcatalog: driver %s carries no spec", name)
		}
		sp, err := driver.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("labcatalog: parse driver %s spec: %w", name, err)
		}
		return sp, nil
	}
	return nil, fmt.Errorf("labcatalog: no lab driver %s", name)
}

// DriverPolls returns each lab driver's poll intervals, in the order its spec
// lists its polls: every `schedule: { every: D }`. A driver with no polls (one
// that only listens) maps to none. The perf gate's window is held to a whole
// multiple of each (#1640).
func DriverPolls() map[string][]time.Duration {
	out := map[string][]time.Duration{}
	for _, d := range Drivers() {
		every := []time.Duration{}
		polls, _ := d.Spec["polls"].([]any)
		for _, p := range polls {
			poll, _ := p.(map[string]any)
			sched, _ := poll["schedule"].(map[string]any)
			s, _ := sched["every"].(string)
			if s == "" {
				continue
			}
			v, err := time.ParseDuration(s)
			if err != nil {
				panic("labcatalog: drivers.yaml: driver " + d.Name + ": schedule every " + s + ": " + err.Error())
			}
			every = append(every, v)
		}
		out[d.Name] = every
	}
	return out
}

// DriverTransports returns the transport each lab driver speaks, its spec's
// `transport`: the kind of work its polls are, which the driver cost table
// rolls its drivers up by (#1871).
func DriverTransports() map[string]string {
	out := map[string]string{}
	for _, d := range Drivers() {
		out[d.Name], _ = d.Spec["transport"].(string)
	}
	return out
}

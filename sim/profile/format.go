package profile

import "gopkg.in/yaml.v3"

// This file is the format: every setting a profile may hold. A key tag names
// the setting, and ",need" marks one a profile cannot leave out.

// FormatVersion is the format this build reads, a profile's spec.version.
const FormatVersion = 1

type file struct {
	At    place
	Name  word `key:"name,need"`
	Label word `key:"label,need"`
	Spec  body `key:"spec,need"`
}

type body struct {
	At            place
	Version       int        `key:"version,need"`
	Manufacturer  word       `key:"manufacturer,need"`
	Model         word       `key:"model,need"`
	ComponentType word       `key:"component_type,need"`
	BootDelay     span       `key:"boot_delay"`
	Models        []model    `key:"models,need"`
	State         *yaml.Node `key:"state,need"`
	Uptime        *uptime    `key:"uptime"`
	Faces         []face     `key:"faces,need"`
	Changes       []change   `key:"changes"`
	Managed       *managed   `key:"managed"`
}

// model is one product the profile simulates. Its state is laid over the
// profile's own, so a size or a version is one line, not another profile.
type model struct {
	At      place
	Product word       `key:"product,need"`
	Model   word       `key:"model,need"`
	Summary word       `key:"summary"`
	State   *yaml.Node `key:"state"`
}

type uptime struct {
	At    place
	Path  word `key:"path,need"`
	Since word `key:"since,need"`
}

// face is one interface the component answers on.
type face struct {
	At       place
	Name     word    `key:"name,need"`
	Protocol word    `key:"protocol,need"`
	Port     int     `key:"port"`
	TLS      bool    `key:"tls"`
	Summary  word    `key:"summary,need"`
	Auth     *auth   `key:"auth"`
	Feed     *feed   `key:"feed"`
	Socket   *socket `key:"socket"`
	System   *system `key:"system"`
	Values   []oid   `key:"values"`
	Routes   []route `key:"routes"`
}

type auth struct {
	At               place
	Type             word `key:"type"`
	User             word `key:"user"`
	Password         word `key:"password"`
	Realm            word `key:"realm"`
	Header           word `key:"header"`
	Key              word `key:"key"`
	Community        word `key:"community"`
	RefusedCommunity word `key:"refused_community"`
}

// feed is the live stream (server-sent events) of an http face.
type feed struct {
	At       place
	Path     word   `key:"path,need"`
	RetryMS  int    `key:"retry_ms"`
	Paths    []word `key:"paths,need"`
	DropPath word   `key:"drop_path"`
}

type socket struct {
	At       place
	Path     word   `key:"path,need"`
	Paths    []word `key:"paths,need"`
	Settable []word `key:"settable"`
	DropPath word   `key:"drop_path"`
}

type system struct {
	At     place
	Descr  word `key:"descr,need"`
	Uptime word `key:"uptime,need"`
}

type oid struct {
	At   place
	OID  word `key:"oid,need"`
	From word `key:"from,need"`
}

// route is one HTTP route. It answers one of three ways: with a document read
// from the state, with a page, or with an answer after it has changed something.
type route struct {
	At            place
	Match         word       `key:"match,need"`
	Summary       word       `key:"summary,need"`
	Example       word       `key:"example"`
	Private       bool       `key:"private"`
	Document      *yaml.Node `key:"document"`
	Page          word       `key:"page"`
	Set           []field    `key:"set"`
	RestartUptime bool       `key:"restart_uptime"`
	Do            word       `key:"do"`
	Reset         []word     `key:"reset"`
	Events        []event    `key:"events"`
	Answer        *yaml.Node `key:"answer"`
}

// field is one value a request sets.
type field struct {
	At      place
	Field   word       `key:"field,need"`
	Kind    word       `key:"kind,need"`
	Paths   []word     `key:"paths,need"`
	Values  []word     `key:"values"`
	Pattern word       `key:"pattern"`
	Default *yaml.Node `key:"default"`
}

// change is what the component does by itself, on a timer.
type change struct {
	At      place
	Name    word    `key:"name,need"`
	Every   span    `key:"every,need"`
	OnStart bool    `key:"on_start"`
	Steps   []step  `key:"steps"`
	Events  []event `key:"events"`
}

// step is one use of a block.
type step struct {
	At        place
	Use       word       `key:"use,need"`
	With      *yaml.Node `key:"with"`
	When      word       `key:"when"`
	Otherwise *yaml.Node `key:"otherwise"`
}

// event is a named occurrence on the component's live feed.
type event struct {
	At   place
	Name word             `key:"name,need"`
	On   []word           `key:"on"`
	When word             `key:"when"`
	Let  map[string]named `key:"let"`
	Data *yaml.Node       `key:"data,need"`
}

// named is a value worked out for an event's text. With decimals it is a number
// written with that many decimals, without it is text.
type named struct {
	At       place
	Value    word `key:"value,need"`
	Decimals *int `key:"decimals"`
}

// managed is what a platform that manages the component can do to it.
type managed struct {
	At     place
	Volume *volume `key:"volume"`
	Reboot word    `key:"reboot"`
}

type volume struct {
	At    place
	Paths []word  `key:"paths,need"`
	OutOf float64 `key:"out_of,need"`
}

// Package scenario is the scale lab's scenario manifest (#1553, epic #1357):
// a vertical environment described once, as site archetypes (one headquarters
// and the kinds of office repeated around it), each archetype's location tree,
// the standards placed at its sites as ratios, and the catalog product filling
// each slot of each standard. A size knob turns it into a concrete plan of
// sites, systems and components (Resolve), the number of sites growing with
// the size between the bounds the manifest declares. Pure: the manifest, the catalog and the
// size come in, the plan goes out, the same plan every time.
//
// The vocabulary is the platform's (#914): a system type here is a standard
// from the template catalog, and every product is a shipped catalog product
// the simulator serves, so the plan is one the dev seed and the simulator can
// both build without new products or profiles.
package scenario

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Manifest is one scenario manifest as written. Every name it holds carries
// the line it was written on, so a refusal names the line to fix.
type Manifest struct {
	// File is the manifest's file name, the prefix of every refusal.
	File        string `yaml:"-"`
	Name        string `yaml:"name"`
	Label       string `yaml:"label"`
	Description string `yaml:"description"`
	// TimeZone is the scenario's home IANA zone (#3219): every calendar time
	// the manifest declares (the calendar's hours, a timetable's periods and
	// term dates, a problem's at) is read on that zone's clock, daylight saving
	// included, so a lab shows its day when its place is awake. Empty is UTC,
	// the clock a lab ran on before. An archetype may override it. LocalZone is a
	// scenario with no place of its own (#4301): it keeps the zone of the computer
	// the lab runs on, which InZone settles.
	TimeZone   Ref         `yaml:"time_zone"`
	Sites      SiteBounds  `yaml:"sites"`
	Standards  []Standard  `yaml:"standards"`
	Archetypes []Archetype `yaml:"archetypes"`
	// Pushers are the services each site has that send their data themselves
	// (#1743, #3633): a simulator profile with a push face (it pushes with a
	// token) or a webhook face (it posts signed webhooks, #1747), how many a
	// site, and how many of the site's systems each speaks for.
	Pushers []Pusher `yaml:"pushers"`
	// Services are the polled cloud services the scenario has (#2765): one
	// account for the whole fleet, not a box in each room or a service a
	// site. Each is a component of a product the simulator serves, placed
	// once at the headquarters and covering every system of the plan, so the
	// simulator knows which rooms it speaks for.
	Services []Service `yaml:"services"`
	// HealthHistory is the past a lab seeded with --health-history carries
	// (#2728); nil when the scenario declares none.
	HealthHistory *HealthHistory `yaml:"health_history"`
	// Calendar is what every simulated room acts out on the simulator's
	// clock (#2757); nil when the scenario declares none.
	Calendar *Calendar `yaml:"calendar"`
	// Lifecycle is the fleet's refresh wave (#3052): where every room sits
	// in its equipment's life; nil when the scenario declares none.
	Lifecycle *Lifecycle `yaml:"lifecycle"`
}

// LocalZone is the time_zone of a scenario that keeps the clock of wherever its
// lab runs (#4301).
const LocalZone = "local"

// FollowsHost says whether the scenario keeps the zone of the computer its lab
// runs on, and nothing has settled which that is.
func (m *Manifest) FollowsHost() bool { return m != nil && m.TimeZone.Name == LocalZone }

// InZone is the manifest with its home zone set to the IANA name zone, or m
// itself for the empty name. An archetype that names a zone of its own keeps it.
func (m *Manifest) InZone(zone string) *Manifest {
	if m == nil || zone == "" {
		return m
	}
	placed := *m
	placed.TimeZone.Name = zone
	return &placed
}

// ZoneOf is the IANA zone a site of the archetype keeps: the archetype's own
// when it declares one, else the scenario's, else "" (UTC) (#3219). A scenario
// that keeps the clock of where it runs is on UTC until InZone says where.
func (m *Manifest) ZoneOf(archetype string) string {
	if m == nil {
		return ""
	}
	for _, a := range m.Archetypes {
		if a.Name.Name == archetype && a.TimeZone.Name != "" {
			return a.TimeZone.Name
		}
	}
	if m.FollowsHost() {
		return "UTC"
	}
	return m.TimeZone.Name
}

// Pusher is one service a scenario places at every site, PerSite of them a
// site, each speaking for Systems of the site's systems, or for every one when
// Systems is omitted. Each is a component the lab seeds. Its profile's face
// says how its data arrives: a push face (a booking service, say) sends it
// itself, as a user the lab seeds, granted telemetry:push on that one
// component, with a token minted per run; a webhook face (the meeting
// platform's account, #1747) posts signed webhooks to an endpoint the lab
// seeds, with a signing secret minted per run. A manages relationship
// ties each of its records to its system.
type Pusher struct {
	Name    Ref  `yaml:"name"`
	Profile Ref  `yaml:"profile"`
	PerSite int  `yaml:"per_site"`
	Systems *int `yaml:"systems"`
	// Label is what its component reads as in a console, as a service's is.
	Label string `yaml:"label"`
	Line  int    `yaml:"-"`
}

// UnmarshalYAML decodes a pusher and keeps its line.
func (p *Pusher) UnmarshalYAML(n *yaml.Node) error {
	type plain Pusher
	if err := decodeKnown(n, (*plain)(p), "name", "profile", "per_site", "systems", "label"); err != nil {
		return err
	}
	p.Line = n.Line
	return nil
}

// Service is one polled cloud service a scenario places once: the name its
// component is made from and the product it is, which the simulator serves.
type Service struct {
	Name    Ref `yaml:"name"`
	Profile Ref `yaml:"profile"`
	// Label is what the service's component reads as in a console (#2757),
	// "UCC Platform" rather than its component type's "UCC Service".
	// Empty leaves the platform's own label.
	Label string `yaml:"label"`
	Line  int    `yaml:"-"`
}

// UnmarshalYAML decodes a service and keeps its line.
func (s *Service) UnmarshalYAML(n *yaml.Node) error {
	type plain Service
	if err := decodeKnown(n, (*plain)(s), "name", "profile", "label"); err != nil {
		return err
	}
	s.Line = n.Line
	return nil
}

// SiteBounds are the fewest and the most sites the scenario resolves to,
// whatever the size: the site count grows with the size and is clamped here.
type SiteBounds struct {
	Min  int `yaml:"min"`
	Max  int `yaml:"max"`
	Line int `yaml:"-"`
}

// Standard is one system type the scenario places: a standard from the
// template catalog, the system type its systems are classified under, and the
// product filling each slot it staffs.
type Standard struct {
	Name       Ref            `yaml:"name"`
	SystemType Ref            `yaml:"system_type"`
	Products   map[string]Ref `yaml:"products"`
	// Control names the slots whose devices also take commands (#2649): each
	// is wired with its product's control face beside the driver that reads
	// it, so a demo can fix a fault from the console. Few, by design: a
	// control face is one more endpoint polling every such device.
	Control []Ref `yaml:"control"`
	// RoomName is what a room of this standard is called when it is known by
	// what it is ("Huddle", "Auditorium"): numbered within its site, a lone one
	// unnumbered. Empty leaves its rooms to the site's naming theme (#2757).
	RoomName string `yaml:"room_name"`
	// Feeds are what the room's power source powers (#2915): each outlet of
	// the slot it names and the slots plugged into it. It is the one
	// declaration of the room's wiring: the seed records each as the fed
	// components' power dependency, and the simulator is handed those, so
	// the platform and the simulator read one fact.
	Feeds []Feed `yaml:"feeds"`
	// Members are components a system of the standard holds in its room
	// that fill no slot (#2932): each named for what it is, the product it
	// is. The dev fleet's unclassified generic device sat in its auditorium
	// this way, and joins the corporate world so.
	Members map[string]Ref `yaml:"members"`
	// SharesRoomWith names the standard whose room a system of this one is
	// bound in (#2934): the k-th system of it at a site sits in the room of
	// that site's k-th system of the named standard, and takes a room of its
	// own when the site has fewer. A room booking sign at a conference room's
	// door is the case: two systems, one room. The named standard is placed
	// before this one wherever both are, so no other system's room moves.
	SharesRoomWith Ref `yaml:"shares_room_with"`
	Line           int `yaml:"-"`
}

// Feed is one outlet of a standard's power source and what is plugged into
// it: From names the slot the power source fills (its first component when
// the slot holds several), Outlet the outlet as the source numbers it from 1,
// and Slots the slots whose every component the outlet powers.
type Feed struct {
	From   Ref   `yaml:"from"`
	Outlet int   `yaml:"outlet"`
	Slots  []Ref `yaml:"slots"`
	Line   int   `yaml:"-"`
}

// UnmarshalYAML decodes a feed and keeps its line.
func (f *Feed) UnmarshalYAML(n *yaml.Node) error {
	type plain Feed
	if err := decodeKnown(n, (*plain)(f), "from", "outlet", "slots"); err != nil {
		return err
	}
	f.Line = n.Line
	return nil
}

// Archetype is one kind of site, each site a campus with its own outpost (one
// outpost per site, #1357): the buildings its rooms are spread over, the ratio of
// each standard among its systems, and how many systems a site of it
// typically has (TypicalSystems), which weighs its share of the size. The
// headquarters is placed exactly once; every other archetype is repeated, its
// Weight its share of the sites besides the headquarters.
type Archetype struct {
	Name           Ref        `yaml:"name"`
	Label          string     `yaml:"label"`
	Headquarters   bool       `yaml:"headquarters"`
	Weight         int        `yaml:"weight"`
	TypicalSystems int        `yaml:"typical_systems"`
	Buildings      []Building `yaml:"buildings"`
	Systems        Ratios     `yaml:"systems"`
	// RoomNames are the naming themes (RoomThemes) its sites take, a headquarters
	// its first and the repeated sites each the next, in turn: a company names
	// its rooms after something, one theme a site (#2757).
	RoomNames []Ref `yaml:"room_names"`
	// OneEach are standards a site of this archetype holds exactly one room
	// of, whatever its size (#2932): placed first in the site's order, each
	// taking its system from the largest of the ratios' shares that holds
	// more than one, so the ratios' standards keep their rooms and their
	// order. A site too small to spare one places none of it.
	OneEach []Ref `yaml:"one_each"`
	// TimeZone is the IANA zone this kind of site keeps (#3219), overriding the
	// scenario's: a satellite campus in another time zone. Empty takes the
	// scenario's.
	TimeZone Ref `yaml:"time_zone"`
	Line     int `yaml:"-"`
}

// Building is one building of a site and how many floors it has.
type Building struct {
	Name   Ref `yaml:"name"`
	Floors int `yaml:"floors"`
}

// Ref is a name and the manifest line it was written on.
type Ref struct {
	Name string
	Line int
}

// UnmarshalYAML reads a scalar name and keeps its line.
func (r *Ref) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: want a name, got a %s", n.Line, nodeKind(n))
	}
	r.Name, r.Line = n.Value, n.Line
	return nil
}

// Ratio is one standard's share of an archetype's systems.
type Ratio struct {
	Standard Ref
	Weight   int
}

// Ratios are an archetype's standards and their ratios, in the order written: the
// order breaks a rounding tie, so it is kept rather than read into a map.
type Ratios []Ratio

// UnmarshalYAML reads a mapping of standard name to ratio, in order.
func (rs *Ratios) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: want a mapping of standard to ratio, got a %s", n.Line, nodeKind(n))
	}
	out := make(Ratios, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		var w int
		if err := v.Decode(&w); err != nil {
			return fmt.Errorf("line %d: the ratio of %q is not a whole number", v.Line, k.Value)
		}
		out = append(out, Ratio{Standard: Ref{Name: k.Value, Line: k.Line}, Weight: w})
	}
	*rs = out
	return nil
}

// UnmarshalYAML decodes a standard and keeps its line.
func (s *Standard) UnmarshalYAML(n *yaml.Node) error {
	type plain Standard
	if err := decodeKnown(n, (*plain)(s), "name", "system_type", "products", "control", "room_name", "feeds", "members", "shares_room_with"); err != nil {
		return err
	}
	s.Line = n.Line
	return nil
}

// UnmarshalYAML decodes an archetype and keeps its line.
func (a *Archetype) UnmarshalYAML(n *yaml.Node) error {
	type plain Archetype
	if err := decodeKnown(n, (*plain)(a), "name", "label", "headquarters", "weight", "typical_systems", "buildings", "systems", "room_names", "one_each", "time_zone"); err != nil {
		return err
	}
	a.Line = n.Line
	return nil
}

// UnmarshalYAML decodes the site bounds and keeps their line.
func (b *SiteBounds) UnmarshalYAML(n *yaml.Node) error {
	type plain SiteBounds
	if err := decodeKnown(n, (*plain)(b), "min", "max"); err != nil {
		return err
	}
	b.Line = n.Line
	return nil
}

// UnmarshalYAML decodes a building, refusing an undeclared field.
func (b *Building) UnmarshalYAML(n *yaml.Node) error {
	type plain Building
	return decodeKnown(n, (*plain)(b), "name", "floors")
}

// decodeKnown decodes a mapping outpost refusing a key it does not list: a
// misspelt key is a refusal, not a silently empty field. It decodes the outpost
// itself, so the lines nested names keep are the file's own.
func decodeKnown(n *yaml.Node, v any, keys ...string) error {
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: want a mapping, got a %s", n.Line, nodeKind(n))
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i]; !slices.Contains(keys, k.Value) {
			return fmt.Errorf("line %d: unknown field %q (want one of %s)", k.Line, k.Value, strings.Join(keys, ", "))
		}
	}
	return n.Decode(v)
}

func nodeKind(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "mapping"
	case yaml.SequenceNode:
		return "list"
	default:
		return "scalar"
	}
}

// Parse reads a manifest's YAML. It checks the shape only; Validate checks
// the names against the catalog.
func Parse(file string, data []byte) (*Manifest, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if len(root.Content) == 0 {
		return nil, fmt.Errorf("%s: the manifest is empty", file)
	}
	m := &Manifest{}
	type plain Manifest
	if err := decodeKnown(root.Content[0], (*plain)(m), "name", "label", "description", "time_zone", "sites", "standards", "archetypes", "pushers", "services", "health_history", "calendar", "lifecycle"); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	m.File = file
	return m, nil
}

//go:embed manifests/*.yaml
var shipped embed.FS

// Names lists the shipped scenario manifests, by name.
func Names() []string {
	entries, err := fs.ReadDir(shipped, "manifests")
	if err != nil {
		panic(err) // the directory is a compile-time constant inside the embed
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, strings.TrimSuffix(e.Name(), ".yaml"))
	}
	sort.Strings(out)
	return out
}

// ErrUnknown is a scenario name no shipped manifest has.
var ErrUnknown = errors.New("scenario: no scenario manifest of that name")

// Shipped parses the shipped manifest of that name. An unknown name is
// ErrUnknown, naming the manifests that exist.
func Shipped(name string) (*Manifest, error) {
	file := name + ".yaml"
	b, err := fs.ReadFile(shipped, "manifests/"+file)
	if err != nil {
		return nil, fmt.Errorf("%w: %q (known: %s)", ErrUnknown, name, strings.Join(Names(), ", "))
	}
	return Parse(file, b)
}

package scenario

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
)

// A Role names a place in a plan by what it is, never by a name a person typed
// (#2932, ADR-2863): an archetype's first site, a standard's k-th system there
// (its room, when a location is meant), a slot's n-th component in that system.
// A scenario's scene (the people, rules, faults and telemetry its world carries
// beside its rooms) refers to the world only through roles, so it holds at any
// size that places what it names, and the names stay the world's own.
//
// The written form is <archetype>[/<standard>[#k][/<slot>[#n]]]: "hq" is the
// headquarters' site, "regional/mr65#2" the second mr65 room of the first
// regional office, "hq/auditorium/dsp" the auditorium's DSP. A building of
// the site is <archetype>@<building> (#3052): "main@engineering" is the main
// campus's engineering building, the place a grant scoped to one building's
// subtree is given on; it names a place, so no standard follows it.
type Role struct {
	Archetype string
	Building  string
	Standard  string
	System    int // 1-based among the site's systems of Standard
	Slot      string
	N         int // 1-based among the slot's components
}

// ParseRole reads a role's written form.
func ParseRole(s string) (Role, error) {
	parts := strings.Split(s, "/")
	if len(parts) > 3 || parts[0] == "" {
		return Role{}, fmt.Errorf("role %q is not <archetype>[/<standard>[#k][/<slot>[#n]]]", s)
	}
	r := Role{Archetype: parts[0], System: 1, N: 1}
	if arch, building, found := strings.Cut(parts[0], "@"); found {
		if arch == "" || building == "" || strings.Contains(building, "@") || len(parts) > 1 {
			return Role{}, fmt.Errorf("role %q is not <archetype>@<building>, which names a building and nothing in it", s)
		}
		r.Archetype, r.Building = arch, building
		return r, nil
	}
	num := func(part string) (string, int, error) {
		name, k, found := strings.Cut(part, "#")
		if name == "" {
			return "", 0, fmt.Errorf("role %q names nothing before a #", s)
		}
		if !found {
			return name, 1, nil
		}
		n, err := strconv.Atoi(k)
		if err != nil || n < 1 {
			return "", 0, fmt.Errorf("role %q: #%s is not a count from 1", s, k)
		}
		return name, n, nil
	}
	var err error
	if len(parts) > 1 {
		if r.Standard, r.System, err = num(parts[1]); err != nil {
			return Role{}, err
		}
	}
	if len(parts) > 2 {
		if r.Slot, r.N, err = num(parts[2]); err != nil {
			return Role{}, err
		}
	}
	return r, nil
}

func (r Role) String() string {
	out := r.Archetype
	if r.Building != "" {
		return out + "@" + r.Building
	}
	if r.Standard != "" {
		out += "/" + r.Standard
		if r.System > 1 {
			out += "#" + strconv.Itoa(r.System)
		}
	}
	if r.Slot != "" {
		out += "/" + r.Slot
		if r.N > 1 {
			out += "#" + strconv.Itoa(r.N)
		}
	}
	return out
}

// Picked is what a role names in a plan: the site, and, as the role goes on,
// the building, or the system and its room, and the component.
type Picked struct {
	Site, Building, System, Room, Component, Product string
}

// Location is the location the role names: the system's room, else the
// building, else the site.
func (p Picked) Location() string {
	switch {
	case p.Room != "":
		return p.Room
	case p.Building != "":
		return p.Building
	}
	return p.Site
}

// Pick finds what a role names in the plan; false when the plan does not place
// it (a size too small for that room, or a slot its standard leaves empty).
func (p *Plan) Pick(r Role) (Picked, bool) {
	for _, site := range p.Sites {
		if site.Archetype != r.Archetype {
			continue
		}
		out := Picked{Site: site.Name}
		if r.Building != "" {
			for _, b := range site.Buildings {
				if b.Name == site.Name+"-"+r.Building {
					out.Building = b.Name
					return out, true
				}
			}
			return Picked{}, false
		}
		if r.Standard == "" {
			return out, true
		}
		k := 0
		for _, sys := range site.Systems {
			if sys.Standard != r.Standard {
				continue
			}
			if k++; k != r.System {
				continue
			}
			out.System, out.Room = sys.Name, sys.Room
			if r.Slot == "" {
				return out, true
			}
			for _, fill := range sys.Slots {
				if fill.Slot == r.Slot && r.N <= fill.Count {
					out.Component, out.Product = ComponentName(sys.Name, fill.Slot, r.N), fill.Product
					return out, true
				}
			}
			return Picked{}, false
		}
		return Picked{}, false
	}
	return Picked{}, false
}

// A scene is content layered onto a scenario's world (#2314's model, #2932):
// the world is the scenario, its rooms and what fills them; a scene adds what
// happens in it, such as the training scene's people, rules and planted
// faults. Scenes are one registry, each a file under scenes/ naming the
// scenario it layers onto, and a lab asks for one by name (--scene). Every
// place a scene names is a Role.

//go:embed scenes/*.yaml
var shippedScenes embed.FS

// ErrUnknownScene is a scene name no shipped scene has.
var ErrUnknownScene = errors.New("scenario: no scene of that name")

// SceneNames lists the shipped scenes, by name.
func SceneNames() []string {
	entries, err := fs.ReadDir(shippedScenes, "scenes")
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

// ShippedScene is the shipped scene of that name as written; an unknown name
// is ErrUnknownScene, naming the scenes that exist.
func ShippedScene(name string) ([]byte, error) {
	b, err := fs.ReadFile(shippedScenes, "scenes/"+name+".yaml")
	if err != nil {
		return nil, fmt.Errorf("%w: %q (known: %s)", ErrUnknownScene, name, strings.Join(SceneNames(), ", "))
	}
	return b, nil
}

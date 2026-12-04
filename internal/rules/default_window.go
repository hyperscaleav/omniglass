package rules

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/hyperscaleav/omniglass/internal/window"
)

// The default window (#3172, epic #3103): an input naming `window: default`
// reads its owner's default window, a json variable resolved through the
// fleet variable cascade (platform, location tree, system tree, component
// tree; the most specific binding wins), so one window is set for the
// platform and overridden where it differs, and no rule is edited to change
// it. The storage layer resolves it at compute time; this is its pure half.

// DefaultWindowVariable is the variable that holds the default window: json,
// {"window": "<window>", "zone": "<IANA zone>"}. Hyphenated, not
// calc_window: a variable's name is an entity name (lowercase letters,
// digits and hyphens).
const DefaultWindowVariable = "calc-window"

// defaultWindowShape says what a default window's value may be.
const defaultWindowShape = `a default window is a json object, {"window": "<window>", "zone": "<IANA zone>"} (zone optional, UTC when absent)`

// fallbackWindow is the default window with none bound anywhere.
const fallbackWindow = "last_30d"

// FallbackWindow is the window a default input reads when no default window
// is bound anywhere in its owner's cascade: the last 30 days.
func FallbackWindow() window.Window {
	w, err := window.Parse(fallbackWindow, "")
	if err != nil {
		panic(err) // a constant of the vocabulary
	}
	return w
}

// ParseDefaultWindow reads a default window variable's value: an object
// naming a window and, optionally, its zone, parsed as an input's window is.
// An unknown field is refused (a misspelt zone would otherwise read UTC
// silently), and so is a default naming the default.
func ParseDefaultWindow(raw []byte) (window.Window, error) {
	var v struct {
		Window *string `json:"window"`
		Zone   string  `json:"zone"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return window.Window{}, fmt.Errorf("%s: %v", defaultWindowShape, err)
		}
		if strings.Contains(err.Error(), "unknown field") {
			return window.Window{}, fmt.Errorf("%v: %s", err, defaultWindowShape)
		}
		return window.Window{}, errors.New(defaultWindowShape)
	}
	if v.Window == nil || *v.Window == "" {
		return window.Window{}, fmt.Errorf("a default window names a window: %s", defaultWindowShape)
	}
	if window.IsDefault(*v.Window) {
		return window.Window{}, errors.New("the default window names a window (e.g. month, last_30d), not the default window itself")
	}
	return window.Parse(*v.Window, v.Zone)
}

// ResolveDefault puts a resolved default window in a default input's place,
// its canonical expression and zone, so the read and the span it records are
// the resolved window's. An input naming a window is returned as it is.
func ResolveDefault(x TypedInput, w window.Window) TypedInput {
	if !window.IsDefault(x.WindowExpr) {
		return x
	}
	x.WindowExpr, x.Zone = w.String(), w.Zone()
	return x
}

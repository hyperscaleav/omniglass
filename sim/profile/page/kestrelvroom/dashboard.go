// Package kestrelvroom is the web admin page of the Kestrel VRoom, which its
// profile names (page: kestrel-vroom). The page stays Go, markup and script as
// they were, until where a profile's pages live is decided (#3520).
package kestrelvroom

import (
	"bytes"
	_ "embed"
	"html/template"

	"github.com/hyperscaleav/omniglass/sim/spec"
)

// dashboardTemplate is the web admin's page: markup only, the data side is the
// typed view below.
//
//go:embed dashboard.html.tmpl
var dashboardTemplate string

// dashboardScript is the page's script, a static asset spliced in as written
// (html/template would otherwise drop its comments).
//
//go:embed dashboard.js
var dashboardScript string

var dashboard = template.Must(template.New("dashboard").Parse(dashboardTemplate))

// view is everything the page shows, read from the component when the page is
// asked for. The template names no state path.
type view struct {
	Hostname, IP, Model, Serial, Firmware string
	InCall                                bool
	Participants                          any
	Muted, CameraOn, Presenting, Standby  bool
	SpeakerLevel                          any
	Resolution                            string
	AppMode, UCCSignIn, TouchPair         string
	Uptime                                int64
	// Script is the page's own script, never component data.
	Script template.JS
}

func viewOf(d spec.Component) view {
	return view{
		Hostname: d.Hostname(), IP: d.IP(), Model: spec.String(d, "configuration.device.model"),
		Serial: spec.String(d, "configuration.device.serial"), Firmware: spec.String(d, "configuration.firmware.version"),
		InCall: spec.Bool(d, "status.call.active"), Participants: d.Read("status.call.participants"),
		Muted: spec.Bool(d, "status.audio.mic_mute"), CameraOn: spec.Bool(d, "status.video.camera_on"),
		Presenting: spec.Bool(d, "status.presentation.local_active"), Standby: spec.String(d, "status.device.power") == "standby",
		SpeakerLevel: d.Read("status.audio.speaker_level"), Resolution: spec.String(d, "status.video.resolution"),
		AppMode: spec.String(d, "status.app.mode"), UCCSignIn: spec.String(d, "status.app.ucc_signin"),
		TouchPair: spec.String(d, "status.peripherals.touch_pair"),
		Uptime:    spec.Int64(d, "status.device.uptime"),
		Script:    template.JS(dashboardScript),
	}
}

// Render answers a request for the page.
func Render(d spec.Component, _ spec.HTTPRequest) spec.HTTPResponse {
	var buf bytes.Buffer
	if err := dashboard.Execute(&buf, viewOf(d)); err != nil {
		return spec.Failure(500, "template error")
	}
	return spec.HTTPResponse{ContentType: "text/html", Body: buf.Bytes()}
}

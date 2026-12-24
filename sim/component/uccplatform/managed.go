package uccplatform

import (
	"math"
	"sort"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
)

// A platform that manages components (#3633): it reboots one and sets its
// volume, each by the id it lists the component under, and it reads that
// volume back. It reaches the component through the world it lists, so it is
// the world's component that changes and the platform that reports it, as a
// real platform's management agent does. The platform holds no copy of the
// volume: what it lists is what the component holds now.
//
//	POST /api/devices/{id}/reboot  restart the component
//	POST /api/devices/{id}/volume  set its output volume, 0 to 100 percent
//	GET  /api/devices/volumes      each component with a volume, token-paged

// refusal is a plain-words refusal in the shape the platform's other errors have.
func refusal(status int, message string) spec.HTTPResponse {
	return spec.HTTPResponse{Status: status, ContentType: "application/json", Body: httpapi.Spaced(map[string]any{"code": status, "message": message})}
}

// managedBy is the component the request names, or the refusal that says why
// there is none: the platform lists no such id (404), or lists it and cannot
// reach it (409), as when the simulator that serves it does not answer.
func managedBy(d spec.Component, r spec.HTTPRequest) (spec.Managed, spec.HTTPResponse, bool) {
	id := r.Params["id"]
	rooms := spec.RoomsOf(d)
	listed := false
	for _, l := range rooms.Listed() {
		listed = listed || l.ID == id
	}
	if !listed {
		return nil, refusal(404, "Device not found: "+id), false
	}
	m, ok := rooms.Manage(id)
	if !ok {
		return nil, refusal(409, "The platform cannot reach device "+id+" to manage it"), false
	}
	return m, spec.HTTPResponse{}, true
}

// percent is a ratio as the platform reports a volume: 0 to 100, one decimal.
func percent(ratio float64) float64 { return math.Round(ratio*1000) / 10 }

func rebootRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	m, res, ok := managedBy(d, r)
	if !ok {
		return res
	}
	if err := m.Reboot(); err != nil {
		return refusal(409, err.Error())
	}
	return ack()
}

func volumeRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	if unreadable(r) {
		return httpapi.Unreadable()
	}
	level, ok := r.Body["volume"].(float64)
	if !ok || level < 0 || level > 100 {
		return refusal(400, "volume must be a number from 0 to 100")
	}
	m, res, ok := managedBy(d, r)
	if !ok {
		return res
	}
	if _, has := m.Volume(); !has {
		return refusal(409, "Device "+r.Params["id"]+" has no volume to set")
	}
	if err := m.SetVolume(level / 100); err != nil {
		return refusal(409, err.Error())
	}
	held, _ := m.Volume()
	return spec.HTTPResponse{ContentType: "application/json", Body: httpapi.Spaced(struct {
		OK     bool    `json:"ok"`
		Volume float64 `json:"volume"`
	}{true, percent(held)})}
}

// volumeRecord is one component's volume on the volumes list.
type volumeRecord struct {
	ID     string  `json:"device_id"`
	Volume float64 `json:"volume"`
}

// volumesRoute lists each listed component the platform can read a volume of,
// by id, a token page at a time.
func volumesRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	rooms := spec.RoomsOf(d)
	var ids []string
	byID := map[string]volumeRecord{}
	left := leftOut(d)
	for _, l := range rooms.Listed() {
		m, ok := rooms.Manage(l.ID)
		if !ok || left[l.ID] {
			continue
		}
		if v, has := m.Volume(); has {
			ids = append(ids, l.ID)
			byID[l.ID] = volumeRecord{ID: l.ID, Volume: percent(v)}
		}
	}
	sort.Strings(ids)
	records, next := pageOf(r, ids, byID)
	return document(struct {
		NextPageToken string         `json:"next_page_token"`
		PageSize      int            `json:"page_size"`
		Volumes       []volumeRecord `json:"volumes"`
	}{next, len(records), records})
}

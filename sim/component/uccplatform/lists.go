package uccplatform

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface/httpapi"
)

// The account's lists answer the shapes the real platform's reference documents
// (#2865, reference/README.md): the room list, the dashboard's rooms with their
// health, issues and selected peripherals, a room's own managed components and details, and the
// management list. Every record is read from what the platform holds and
// what the world lists; the JSON keys are the reference's, so a client of the real
// API reads them.

// peripheral is the kinds that are a room's peripherals rather than components the
// platform manages: named on the dashboard, never on the management list.
var peripheral = map[string]bool{"camera": true, "microphone": true}

// managedKind is how the platform lists a component of this kind, and whether it
// manages it at all: a peripheral it does not; a kind it has no number for (one a
// demo reported through the platform's own route with no type) it lists as a room
// computer.
func managedKind(kind string) (struct {
	number int
	label  string
}, bool) {
	if peripheral[kind] {
		return managed["codec"], false
	}
	if k, ok := managed[kind]; ok {
		return k, true
	}
	return managed["codec"], true
}

// managed is how the platform lists a component it manages: the management
// list's type number and the type name a room's list of them gives. A camera or a
// microphone is not managed: it is one of the room's peripherals,
// named on the dashboard and reported by an issue when it disconnects.
var managed = map[string]struct {
	number int
	label  string
}{
	"codec":            {0, "Room Computer"},
	"bar":              {0, "Room Computer"},
	"controller":       {1, "Controller"},
	"scheduling-panel": {2, "Scheduling Display"},
}

// Manages reports whether the platform manages a component of this kind, listing it
// and having the lab's installer bind it.
func Manages(kind string) bool {
	_, ok := managedKind(kind)
	return ok
}

// issueKind is an issue the platform reports of a room, in the reference's words,
// with the words that clear it, its issue type and the issue post's component number.
type issueKind struct {
	issue, cleared       string
	alertType, component int
}

var (
	issueOffline    = issueKind{"Room is offline", "Room is online", 3, 1}
	issueController = issueKind{"Room Controller disconnected", "Room Controller connected", 1, 2}
	issueScheduling = issueKind{"Scheduling Display disconnected", "Scheduling Display connected", 1, 3}
	issueMicrophone = issueKind{"Selected microphone has disconnected", "Selected microphone is reconnected", 2, 4}
	issueCamera     = issueKind{"Selected camera has disconnected", "Selected camera is reconnected", 2, 5}
)

// issueKinds is every issue by its words.
var issueKinds = func() map[string]issueKind {
	out := map[string]issueKind{}
	for _, k := range []issueKind{issueOffline, issueController, issueScheduling, issueMicrophone, issueCamera} {
		out[k.issue] = k
	}
	return out
}()

// statusOf is a room's status as the reference names it, from the state the
// platform holds.
func statusOf(state string) string {
	switch state {
	case "in-call":
		return "InMeeting"
	case "offline":
		return "Offline"
	}
	return "Available"
}

// digits is a deterministic run of n decimal digits drawn from a seed.
func digits(seed string, n int) string {
	sum := sha256.Sum256([]byte("ucc-platform:" + seed))
	v := binary.BigEndian.Uint64(sum[:8])
	out := make([]byte, n)
	for i := range out {
		out[i] = byte('0' + v%10)
		v /= 10
	}
	return string(out)
}

// activationCode is a room's activation code, stable for its id.
func activationCode(id string) string {
	d := digits(id, 16)
	return d[0:4] + "-" + d[4:8] + "-" + d[8:12] + "-" + d[12:16]
}

// locationID is the id the platform gives a building, stable for it; none for a
// room in no building.
func locationID(site, building string) string {
	if building == "" {
		return ""
	}
	return "loc-" + digits(site+"/"+building, 10)
}

// iso is a unix time as the reference writes one, empty for none.
func iso(unix int64) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).UTC().Format(time.RFC3339)
}

// room is one room as the platform answers it, read from what it holds and the
// components the world lists in it.
type room struct {
	id, name, state, location, locationID string
	meeting, topic, host                  string
	participants, start                   int64
	camera, microphone, speaker, address  string
	issues                                []string
	peripherals                           []peripheralRecord
}

// peripheralRecord is one of a room's peripherals as the dashboard page lists it
// (#2865): the reference's room-peripherals item (id, name), flattened with
// the room it is in, the list it is on (camera, microphone, speaker), and its
// status in the reference's words. The reference lists a room's peripherals on
// that room alone (one request per room, which no driver declares yet), so the
// page carries them, the extension reference/README.md names.
type peripheralRecord struct {
	RoomID string `json:"room_id"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
}

// peripheralOf is a listed component as one of its room's peripherals of a
// kind; id names it (a built-in one's is its room computer's, suffixed).
func peripheralOf(room string, l *listed, id, kind string) peripheralRecord {
	status := "Online"
	if l.status == "offline" {
		status = "Offline"
	}
	return peripheralRecord{RoomID: room, ID: id, Name: l.name, Kind: kind, Status: status}
}

// health is the room's health as the platform rates it: critical when the room is
// offline, warning while it reports an issue, else healthy.
func (r room) health() string {
	switch {
	case r.state == "offline":
		return "critical"
	case len(r.issues) > 0:
		return "warning"
	}
	return "healthy"
}

// roomsOf is every room the platform holds, in id order, with what its listed
// components say of it: the selected camera, microphone and speaker (a camera or a
// microphone of its own, else its room computer's), the address of its room
// computer, and an issue for each managed component or peripheral the world has
// unplugged. A room that reads offline reports that issue alone.
func roomsOf(d spec.Component) []room {
	held, _ := d.Read(pathRooms).(map[string]any)
	return roomsFrom(d, held)
}

// roomsFrom is roomsOf over the rooms given, as a tick about to write them holds them.
func roomsFrom(d spec.Component, held map[string]any) []room {
	byRoom := map[string][]listed{}
	for _, l := range components(d) {
		byRoom[l.room] = append(byRoom[l.room], l)
	}
	out := make([]room, 0, len(held))
	for id, v := range held {
		m, _ := v.(map[string]any)
		r := room{id: id, name: orText(m["name"], id), state: orText(m["state"], "idle"), location: orText(m["location"], ""),
			locationID: orText(m["location_id"], ""), meeting: orText(m["meeting"], ""), topic: orText(m["topic"], ""), host: orText(m["host"], ""),
			participants: spec.Whole(m["participants"]), start: spec.Whole(m["start"])}
		var computer, camera, microphone *listed
		var down []issueKind
		var cameras, microphones []peripheralRecord
		for i := range byRoom[id] {
			l := &byRoom[id][i]
			switch l.kind {
			case "codec", "bar":
				if computer == nil || l.kind == "bar" {
					computer = l
				}
			case "camera":
				if camera == nil {
					camera = l
				}
				cameras = append(cameras, peripheralOf(id, l, l.id, "camera"))
			case "microphone":
				if microphone == nil {
					microphone = l
				}
				microphones = append(microphones, peripheralOf(id, l, l.id, "microphone"))
			}
			if l.status != "offline" {
				continue
			}
			switch l.kind {
			case "controller":
				down = append(down, issueController)
			case "scheduling-panel":
				down = append(down, issueScheduling)
			case "camera":
				down = append(down, issueCamera)
			case "microphone":
				down = append(down, issueMicrophone)
			}
		}
		if computer != nil {
			r.camera, r.microphone, r.speaker, r.address = computer.name, computer.name, computer.name, computer.address
			// A room computer's built-in camera and microphone stand in
			// where the room has none of its own; its speaker always.
			if len(cameras) == 0 {
				cameras = append(cameras, peripheralOf(id, computer, computer.id+"-camera", "camera"))
			}
			if len(microphones) == 0 {
				microphones = append(microphones, peripheralOf(id, computer, computer.id+"-microphone", "microphone"))
			}
			r.peripherals = append(r.peripherals, peripheralOf(id, computer, computer.id+"-speaker", "speaker"))
		}
		r.peripherals = append(append(cameras, microphones...), r.peripherals...)
		if camera != nil {
			r.camera = camera.name
		}
		if microphone != nil {
			r.microphone = microphone.name
		}
		// An offline room's own issue leads, and the issues it had stay: a
		// peripheral still unplugged is not cleared by the room going dark.
		if r.state == "offline" {
			down = append([]issueKind{issueOffline}, down...)
		}
		seen := map[string]bool{}
		for _, k := range down {
			if !seen[k.issue] {
				seen[k.issue] = true
				r.issues = append(r.issues, k.issue)
			}
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// roomRecord is one room of the room list.
type roomRecord struct {
	ActivationCode string   `json:"activation_code"`
	ID             string   `json:"id"`
	LocationID     string   `json:"location_id"`
	Name           string   `json:"name"`
	RoomID         string   `json:"room_id"`
	Status         string   `json:"status"`
	TagIDs         []string `json:"tag_ids"`
}

func (r room) record() roomRecord {
	return roomRecord{ActivationCode: activationCode(r.id), ID: r.id, LocationID: r.locationID, Name: r.name, RoomID: r.id, Status: statusOf(r.state), TagIDs: []string{}}
}

// liveMeeting is the meeting a room holds, empty when none.
type liveMeeting struct {
	ID                 int64  `json:"id"`
	UUID               string `json:"uuid"`
	Topic              string `json:"topic"`
	Host               string `json:"host"`
	StartTime          string `json:"start_time"`
	Duration           string `json:"duration"`
	Participants       int64  `json:"participants"`
	InRoomParticipants int64  `json:"in_room_participants"`
}

// dashboardRecord is one room of the dashboard, its live meeting carried on the
// list as well as on the room's details (the extension reference/README.md names).
type dashboardRecord struct {
	AccountType   string      `json:"account_type"`
	CalendarName  string      `json:"calender_name"`
	Camera        string      `json:"camera"`
	ComputerIP    string      `json:"device_ip"`
	Email         string      `json:"email"`
	Health        string      `json:"health"`
	ID            string      `json:"id"`
	Issues        []string    `json:"issues"`
	LastStartTime string      `json:"last_start_time"`
	Location      string      `json:"location"`
	LocationID    string      `json:"location_id"`
	Microphone    string      `json:"microphone"`
	RoomName      string      `json:"room_name"`
	Speaker       string      `json:"speaker"`
	Status        string      `json:"status"`
	LiveMeeting   liveMeeting `json:"live_meeting"`
}

func (r room) dashboard(now time.Time) dashboardRecord {
	rec := dashboardRecord{AccountType: "Work Email", CalendarName: r.name, Camera: r.camera, Email: r.id + "@rooms.example",
		Health: r.health(), ID: r.id, Issues: append([]string{}, r.issues...), LastStartTime: iso(r.start), Location: r.location,
		LocationID: r.locationID, Microphone: r.microphone, RoomName: r.name, Speaker: r.speaker, Status: statusOf(r.state)}
	if r.address != "" {
		rec.ComputerIP = "Computer : " + r.address
	}
	if r.state == "in-call" {
		rec.LiveMeeting = liveMeeting{ID: r.start, UUID: r.meeting, Topic: r.topic, Host: r.host, StartTime: iso(r.start),
			Participants: r.participants, InRoomParticipants: r.participants}
		if r.start > 0 {
			mins := int64(now.Sub(time.Unix(r.start, 0)).Minutes())
			rec.LiveMeeting.Duration = fmt.Sprintf("%02d:%02d", mins/60, mins%60)
		}
	}
	return rec
}

// pageOf is one token page of the records whose ids are given, in id order.
func pageOf[T any](r spec.HTTPRequest, ids []string, byID map[string]T) (records []T, next string) {
	ids, next = httpapi.Cut(ids, httpapi.Cloud.After(r.Query), httpapi.Cloud.Size(r.Query))
	records = make([]T, len(ids))
	for i, id := range ids {
		records[i] = byID[id]
	}
	return records, next
}

// document is a JSON answer, indented as the reference's examples are.
func document(v any) spec.HTTPResponse {
	b, _ := json.MarshalIndent(v, "", "  ")
	return spec.HTTPResponse{ContentType: "application/json", Body: append(b, '\n')}
}

// notFound is the reference's refusal of a room id the account does not hold.
func notFound(id string) spec.HTTPResponse {
	b, _ := json.Marshal(map[string]any{"code": 1012, "message": "Room not found: " + id})
	return spec.HTTPResponse{Status: 404, ContentType: "application/json", Body: b}
}

// roomsRoute lists the account's rooms a page at a time: a token names the last room
// of the page before, a size caps the page. A room is Available, InMeeting or Offline.
func roomsRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	all := listedRooms(d)
	ids, byID := make([]string, len(all)), map[string]roomRecord{}
	for i, rm := range all {
		ids[i], byID[rm.id] = rm.id, rm.record()
	}
	records, next := pageOf(r, ids, byID)
	return document(struct {
		NextPageToken string       `json:"next_page_token"`
		PageSize      int          `json:"page_size"`
		Rooms         []roomRecord `json:"rooms"`
	}{next, len(records), records})
}

// dashboardRoomsRoute is the dashboard's room list, token-paged like the room list,
// with the page's number, the count of pages and the total the account holds.
func dashboardRoomsRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	all := listedRooms(d)
	ids, byID := make([]string, len(all)), map[string]dashboardRecord{}
	for i, rm := range all {
		ids[i], byID[rm.id] = rm.id, rm.dashboard(d.Now())
	}
	size := httpapi.Cloud.Size(r.Query)
	records, next := pageOf(r, ids, byID)
	peripherals := []peripheralRecord{}
	byRoom := map[string][]peripheralRecord{}
	for _, rm := range all {
		byRoom[rm.id] = rm.peripherals
	}
	for _, rec := range records {
		peripherals = append(peripherals, byRoom[rec.ID]...)
	}
	number := 1
	if after := httpapi.Cloud.After(r.Query); after != "" {
		number = (sort.SearchStrings(ids, after)+1)/size + 1
	}
	return document(struct {
		NextPageToken string            `json:"next_page_token"`
		PageCount     int               `json:"page_count"`
		PageNumber    int               `json:"page_number"`
		PageSize      int               `json:"page_size"`
		TotalRecords  int               `json:"total_records"`
		Rooms         []dashboardRecord `json:"rooms"`
		// The page's rooms' peripherals (the extension peripheralRecord names).
		Peripherals []peripheralRecord `json:"peripherals"`
	}{next, (len(ids) + size - 1) / size, number, size, len(ids), records, peripherals})
}

// roomByID is the room the path names, if the account holds it.
func roomByID(d spec.Component, r spec.HTTPRequest) (room, bool) {
	id := r.Params["id"]
	for _, rm := range roomsOf(d) {
		if rm.id == id {
			return rm, true
		}
	}
	return room{}, false
}

// pastMeetings is a room's past meetings, which the platform does not simulate:
// an empty page for today.
type pastMeetings struct {
	From          string `json:"from"`
	To            string `json:"to"`
	NextPageToken string `json:"next_page_token"`
	PageCount     int    `json:"page_count"`
	PageSize      int    `json:"page_size"`
	TotalRecords  int    `json:"total_records"`
	Meetings      []any  `json:"meetings"`
}

// dashboardRoomRoute is one room's details: the dashboard's record and the meeting
// it holds.
func dashboardRoomRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	rm, ok := roomByID(d, r)
	if !ok {
		return notFound(r.Params["id"])
	}
	day := d.Now().UTC().Format("2006-01-02")
	// The details carry the list's record but its location id, which the
	// reference's details do not.
	var doc map[string]any
	b, _ := json.Marshal(rm.dashboard(d.Now()))
	_ = json.Unmarshal(b, &doc)
	delete(doc, "location_id")
	doc["past_meetings"] = pastMeetings{From: day, To: day, PageSize: httpapi.Cloud.Default, Meetings: []any{}}
	return document(doc)
}

// roomComponentRecord is one managed component of a room's list of them.
type roomComponentRecord struct {
	AppVersion   string `json:"app_version"`
	Kind         string `json:"device_type"`
	ID           string `json:"id"`
	RoomName     string `json:"room_name"`
	Status       string `json:"status"`
	Hostname     string `json:"device_hostname"`
	Manufacturer string `json:"device_manufacturer"`
	Model        string `json:"device_model"`
	Firmware     string `json:"device_firmware"`
	IPAddress    string `json:"ip_address"`
}

// roomComponentsRoute is one room's managed components, unpaged as the reference's list is.
func roomComponentsRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	rm, ok := roomByID(d, r)
	if !ok {
		return notFound(r.Params["id"])
	}
	out := []roomComponentRecord{}
	for _, l := range components(d) {
		kind, isManaged := managedKind(l.kind)
		if l.room != rm.id || !isManaged {
			continue
		}
		status := "Online"
		if l.status == "offline" {
			status = "Offline"
		}
		out = append(out, roomComponentRecord{AppVersion: l.firmware, Kind: kind.label, ID: l.id, RoomName: rm.name, Status: status,
			Hostname: l.name, Manufacturer: l.manufacturer, Model: l.model, Firmware: l.firmware, IPAddress: l.address})
	}
	return document(struct {
		Components []roomComponentRecord `json:"devices"`
	}{out})
}

// listed is a component the account knows: one a room of the world places, or one
// the platform holds that no room does.
type listed struct {
	id, name, room, kind, status, firmware string
	manufacturer, model, address           string
	serial, mac                            string
	lastSeen                               int64
}

// components is every component the account knows in id order: the components of
// the rooms the world covers (online and seen now, or offline and seen since the
// arbiter had them unplugged) and the ones the platform holds that no room places
// (as it holds them, seen now when it holds no time).
func components(d spec.Component) []listed {
	now := d.Now().Unix()
	out := componentsHeld(d, now)
	left := leftOut(d)
	if len(left) == 0 {
		return out
	}
	return slices.DeleteFunc(out, func(l listed) bool { return left[l.id] })
}

// leftOut is the ids the left_out fault names: components the platform still
// has and no longer lists, in any list it serves.
func leftOut(d spec.Component) map[string]bool { return idsAt(d, pathLeftOut) }

// roomsLeftOut is the rooms the platform still has and no longer names, in any
// list it serves and any post it sends by itself.
func roomsLeftOut(d spec.Component) map[string]bool { return idsAt(d, pathRoomsLeft) }

// listedRooms is the rooms the account's lists name.
func listedRooms(d spec.Component) []room {
	left := roomsLeftOut(d)
	return slices.DeleteFunc(roomsOf(d), func(r room) bool { return left[r.id] })
}

// idsAt is the ids held at a path as one text, separated by commas or spaces.
func idsAt(d spec.Component, path string) map[string]bool {
	out := map[string]bool{}
	for _, id := range strings.FieldsFunc(spec.String(d, path), func(r rune) bool { return r == ',' || r == ' ' }) {
		out[id] = true
	}
	return out
}

func componentsHeld(d spec.Component, now int64) []listed {
	var out []listed
	known := map[string]bool{}
	for _, l := range spec.RoomsOf(d).Listed() {
		known[l.ID] = true
		item := listed{id: l.ID, name: l.Name, room: l.System, kind: l.Type, status: "online", firmware: l.Firmware,
			manufacturer: l.Manufacturer, model: l.Model, address: l.Address, serial: l.Serial, mac: l.MAC, lastSeen: now}
		if l.Offline {
			item.status, item.lastSeen = "offline", l.Since
		}
		out = append(out, item)
	}
	held, _ := d.Read(pathComponents).(map[string]any)
	for id, v := range held {
		// A world that lists components is the account's (#2932): the dev
		// fleet's fixture components go, but for the spare one, which is in no
		// room of it; one a route reported stays.
		worldly := len(known) > 0 && fixtureComponent(id)
		if known[id] || (worldly && id != spareComponent) {
			continue
		}
		m, _ := v.(map[string]any)
		room := orText(m["room_id"], "")
		if worldly {
			room = ""
		}
		seen := spec.Whole(m["last_seen"])
		if seen <= 0 {
			seen = now
		}
		out = append(out, listed{id: id, name: orText(m["name"], id), room: room, kind: orText(m["type"], ""),
			status: orText(m["status"], "online"), firmware: orText(m["firmware"], ""), lastSeen: seen,
			manufacturer: orText(m["vendor"], ""), model: orText(m["model"], ""), serial: orText(m["serial"], ""), mac: orText(m["mac"], "")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// managedRecord is one managed component of the management list.
type managedRecord struct {
	ID                    string `json:"device_id"`
	Name                  string `json:"device_name"`
	MAC                   string `json:"mac_address"`
	Serial                string `json:"serial_number"`
	Vendor                string `json:"vendor"`
	Model                 string `json:"model"`
	AppVersion            string `json:"app_version"`
	EnrolledInManagement  bool   `json:"enrolled_in_management"`
	ConnectedToManagement bool   `json:"connected_to_management"`
	RoomID                string `json:"room_id"`
	RoomName              string `json:"room_name"`
	Kind                  int    `json:"device_type"`
	State                 int    `json:"device_status"`
	LastOnline            string `json:"last_online"`
}

// componentsRoute is the management list: every managed component on the
// account, token-paged like the rooms, in id order. A camera or a microphone is
// not managed and is not listed.
func componentsRoute(d spec.Component, r spec.HTTPRequest) spec.HTTPResponse {
	names := map[string]string{}
	held, _ := d.Read(pathRooms).(map[string]any)
	for id, v := range held {
		m, _ := v.(map[string]any)
		names[id] = orText(m["name"], id)
	}
	var ids []string
	byID := map[string]managedRecord{}
	for _, l := range components(d) {
		kind, ok := managedKind(l.kind)
		if !ok {
			continue
		}
		status := 1
		if l.status == "offline" {
			status = 0
		}
		ids = append(ids, l.id)
		byID[l.id] = managedRecord{ID: l.id, Name: l.name, MAC: l.mac, Serial: l.serial, Vendor: l.manufacturer, Model: l.model, AppVersion: l.firmware,
			EnrolledInManagement: true, ConnectedToManagement: status == 1, RoomID: l.room, RoomName: names[l.room],
			Kind: kind.number, State: status, LastOnline: iso(l.lastSeen)}
	}
	records, next := pageOf(r, ids, byID)
	return document(struct {
		NextPageToken string          `json:"next_page_token"`
		PageSize      int             `json:"page_size"`
		Managed       []managedRecord `json:"devices"`
	}{next, len(records), records})
}

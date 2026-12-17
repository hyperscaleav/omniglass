# Reference shapes for the UCC platform

The simulated UCC platform (`ucc-platform`; "meeting platform" is its synonym) is
designed to the public REST and webhook
reference of a real cloud UCC platform's room admin plane, under our own names (#2790,
#2865). The JSON files here are that reference's documented example bodies, one per surface,
kept so the simulator and the drivers are held to what a real account answers rather than to
what we remember of it. `TestThePlatformAnswersTheReferenceShapes` (in `../reference_test.go`)
reads every file named in the table below and fails when a field the simulator answers is
missing from, or of another JSON kind than, the reference.

## Where they come from

Read on 2026-12-03 from the vendor's developer documentation, which publishes each API as an
OpenAPI 3.1.1 rendering in Markdown beside the HTML page:

| File | Reference operation | Doc page |
| --- | --- | --- |
| `rooms-list.json` | List rooms, `GET /rooms` | https://developers.zoom.us/docs/api/rooms/ (`rooms.md`) |
| `room-profile.json` | Get a room profile, `GET /rooms/{roomId}` | https://developers.zoom.us/docs/api/rooms/ |
| `room-devices.json` | List a room's devices, `GET /rooms/{roomId}/devices` | https://developers.zoom.us/docs/api/rooms/ |
| `room-peripherals.json` | Get device information (cameras, microphones, speakers), `GET /rooms/{roomId}/device_profiles/devices` | https://developers.zoom.us/docs/api/rooms/ |
| `dashboard-rooms-list.json` | Dashboard: list rooms (status, health, issues), `GET /metrics/zoomrooms` | https://developers.zoom.us/docs/api/accounts/ (`accounts.md`, Dashboards tag) |
| `dashboard-room-detail.json` | Dashboard: a room's details and live meeting, `GET /metrics/zoomrooms/{zoomroomId}` | https://developers.zoom.us/docs/api/accounts/ |
| `dashboard-top-issues.json` | Dashboard: top 25 issues, `GET /metrics/zoomrooms/issues` | https://developers.zoom.us/docs/api/accounts/ |
| `dashboard-rooms-with-issues.json` | Dashboard: top 25 rooms with issues, `GET /metrics/issues/zoomrooms` | https://developers.zoom.us/docs/api/accounts/ |
| `dashboard-room-issues.json` | Dashboard: one room's issues, `GET /metrics/issues/zoomrooms/{zoomroomId}` | https://developers.zoom.us/docs/api/accounts/ |
| `devices-list.json` | Device management: list devices, `GET /devices` | https://developers.zoom.us/docs/api/meetings/ (`meetings.md`, Devices tag) |
| `dashboard-meeting-participants.json` | Dashboard: a meeting's participants, `GET /metrics/meetings/{meetingId}/participants` | https://developers.zoom.us/docs/api/accounts/ |
| `past-meeting-participants.json` | A past meeting's participants, `GET /past_meetings/{meetingId}/participants` | https://developers.zoom.us/docs/api/meetings/ (`meetings.md`, Meetings tag) |
| `webhook-meeting-started.json` | Event `meeting.started` | https://developers.zoom.us/docs/api/meetings/events/ |
| `webhook-meeting-ended.json` | Event `meeting.ended` | https://developers.zoom.us/docs/api/meetings/events/ |
| `webhook-participant-joined.json` | Event `meeting.participant_joined` | https://developers.zoom.us/docs/api/meetings/events/ |
| `webhook-participant-left.json` | Event `meeting.participant_left` | https://developers.zoom.us/docs/api/meetings/events/ |
| `webhook-room-alert.json` | Event `zoomroom.alert` | https://developers.zoom.us/docs/api/rooms/events/ |
| `webhook-room-delayed-alert.json` | Event `zoomroom.delayed_alert` (the same body, five minutes late) | https://developers.zoom.us/docs/api/rooms/events/ |

The examples are the documentation's own, with one change: every vendor name in a key or a value
is translated into our vocabulary (the simulator names no real company, and
`TestCatalogNamesNoRealCompany` holds this directory to it like any family source). The
translations, each applied verbatim:

| Reference | Here |
| --- | --- |
| key `zoom_rooms` (dashboard lists) | `rooms` |
| key `zoom_rooms_count` | `rooms_count` |
| keys `zoom_number`, `zoom_thin_client_plugin_version` (participants) | `platform_number`, `thin_client_plugin_version` |
| key `zoom_room_type`, value `ZoomRoom` | `room_type`, `Room` |
| keys `enrolled_in_zdm`, `connected_to_zdm` | `enrolled_in_management`, `connected_to_management` |
| keys naming the vendor's display (`..._zoom_rooms...`) | the same with `room` |
| issue `Zoom room is offline` | `Room is offline` |
| device type `Zoom Rooms Computer` (enum, not in an example) | `Room Computer` |
| event `zoomroom.alert` | `room.issue` (an alert is an alarm in our vocabulary; this is the platform raising or clearing an issue) |
| example vendor, model, OS and peripheral names of real companies | fictional or generic ones |

The reference itself misspells the dashboard's calendar field `calender_name`; the simulator
answers it as spelled, since a client of the real API reads that key.

## What the simulator answers, and where

| Reference | Simulated route | Read by |
| --- | --- | --- |
| `GET /rooms` | `GET /api/rooms` (token-paged) | `ucc-rooms` poll `rooms` |
| `GET /metrics/zoomrooms` | `GET /api/metrics/rooms` (token-paged) | `ucc-rooms` polls `dashboard` and `peripherals` |
| `GET /metrics/zoomrooms/{id}` | `GET /api/metrics/rooms/{id}` | nothing yet (one request per room) |
| `GET /rooms/{roomId}/devices` | `GET /api/rooms/{id}/devices` | nothing yet (one request per room) |
| `GET /devices` | `GET /api/devices` (token-paged) | `ucc-rooms` poll `devices` |
| `meeting.started`, `meeting.ended`, `meeting.participant_joined`, `meeting.participant_left` | posted in the reference's envelope (header `room.meeting.*`, `room.participant.*`) | `ucc-webhook` listeners `room-meeting-*`, `room-participant-*`, by the meeting's host |
| `zoomroom.alert` | posted as `room.issue` | `ucc-webhook` listener `room-issue`, event type `room-issue` |
| `GET /rooms/{roomId}`, the monthly issue reports | not simulated | |
| `GET /rooms/{roomId}/device_profiles/devices` | not simulated per room; its items ride the dashboard page (below) | |
| the participant lists | not simulated, deferred (below) | |

Facts the reference documents and the simulator follows:

- A room's `status` is one of `Offline`, `Available`, `InMeeting`, `UnderConstruction`.
- A managed device's `device_status` is `1` online, `0` offline, `-1` unlinked; its `device_type`
  is `0` room computer, `1` controller, `2` scheduling display, `3` control system, `4` whiteboard,
  `5` phone appliance, `6` room computer with controller. Cameras, microphones and speakers are no
  managed device: a room's device information lists its cameras, microphones and speakers, the
  dashboard names the selected one of each, and an issue says when one has disconnected
  (`Selected camera has disconnected`).
- An issue is one of the documented strings (`Room Controller disconnected`, `Selected camera has
  disconnected`, `Selected microphone has disconnected`, `Selected speaker has disconnected`,
  `Room is offline`, `{name} disconnected` for Room Computer, Controller or Scheduling Display, and
  their reconnected forms).
- An alert's `alert_kind` is `1` triggered, `2` cleared, `3` observed, `4` other; its `component`
  is `1` room computer, `2` controller, `3` scheduling display, `4` microphone, `5` camera,
  `6` speaker, `0` other; its `alert_type` is `1` controller or scheduling display disconnected,
  `2` selected microphone, speaker or camera disconnected, `3` room offline, and so on.
- The lists page by `next_page_token` and `page_size`, the token empty on the last page.

Where the reference is silent, and what the simulator does there:

- **Health.** The dashboard's `health` is not enumerated; its examples show `critical`. The
  simulator answers `healthy`, `warning` (an issue, the room still up) or `critical` (the room
  offline), and the catalog's `platform-health` holds no enum, so a real value it does not know
  still lands.
- **The live meeting and the peripherals on the list.** The reference carries `live_meeting` on one
  room's details and a room's cameras, microphones and speakers on that room's device information,
  one request per room each. The engine reads no per-room request yet, so the simulated dashboard
  page carries the same `live_meeting` object on each room (empty when none is held) and a top-level
  `peripherals` list of the page's rooms' peripherals: the reference's item (`id`, `name`) with the
  room it is in (`room_id`), the list it is on (`kind`: camera, microphone, speaker) and its status
  in the reference's words (`Online`, `Offline`). These are the fields the simulator answers that
  the reference does not, and the shape test names them as the extensions they are.
- **Meeting and participant webhooks name no room.** The reference's `meeting.*` bodies describe
  the meeting (`payload.object.id`, `uuid`, `topic`, `host_id`, `start_time`), not the room it is
  held in. The simulated posts are that envelope; the room is the meeting's host, the room's own
  account, whose user id the simulator makes the room's id, so the room's observation relationship places
  it. A participant post names the participant (`participant.user_name`), not the headcount.
- **MAC addresses.** The reference writes one as `01-23-45-67-89-AB`. The simulator writes it as every
  simulated component does, `01:23:45:67:89:ab`, since a driver cannot rewrite one into the other yet, and a
  match compares the two as they are written (#3760).
- **Which rooms the account holds.** A room is listed when something in it is signed in (a codec, a bar, a
  controller or a scheduling panel), so a sign's room is not. One device, `zd-spare-bar`, is in no room and
  stands for a device nobody has added to Omniglass (#3760).
- **Device status changes post nothing.** The reference has no device-status event; a
  disconnected controller or scheduling display is a room issue post. The simulated
  `device.status.changed` post stays a route-driven extension.

## Recorded and deferred

Two kinds of data the reference returns are recorded here and deliberately not collected:

- **Bookings and schedules.** The room profile's `calendar_resource_id` and check-in settings,
  and the dashboard's `calender_name`, are the room's calendar. Bookings are being designed as a
  concept of their own (many booking sources), so the simulator answers these fields for shape
  and no driver reads them.
- **Participants.** A meeting's participant list (`dashboard-meeting-participants.json`,
  `past-meeting-participants.json`) is recorded for #3063, which makes meetings and participants
  first-class records. Until then the platform posts a participant's join and leave in the
  reference's envelope (`webhook-participant-joined.json`, `webhook-participant-left.json`), which
  name the participant and not the headcount; `ucc-webhook` lands each as an event on the room, and
  the headcount comes from the dashboard's live meeting.

## Refreshing them

1. Fetch the Markdown renderings (`https://developers.zoom.us/docs/api/rooms.md`, `accounts.md`,
   `meetings.md`, `rooms/events.md`, `meetings/events.md`) into a scratch directory outside the repo.
2. For each operation in the first table, copy the `**Example:**` block that follows its heading
   (`### List Zoom Rooms` appears in both `rooms.md` and `accounts.md`: the first is the rooms list,
   the second the dashboard list).
3. Apply the translations above, then run `go test ./sim/component/uccplatform/ -count=1`: the
   catalog guard refuses a vendor name that slipped through, and the shape test names any field
   the simulator answers that the new reference no longer documents.
4. Update the read date at the top of this file.

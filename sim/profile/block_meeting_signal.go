package profile

import (
	"github.com/hyperscaleav/omniglass/sim/behave"
	"github.com/hyperscaleav/omniglass/sim/spec"
	"github.com/hyperscaleav/omniglass/sim/surface"
)

// meetingSignalBlock is a signal that is there while the room's meeting is held
// and gone between meetings and through a no-show (behave.ExtenderSignal). In a
// room with no calendar it stays as it was.
var meetingSignalBlock = block{
	takes: []setting{{name: "path", is: pathOfText}, {name: "present", is: aText}, {name: "absent", is: aText}},
	make: func(s settings) part {
		path, words := s.text("path"), behave.ExtenderParams{Present: s.text("present"), Absent: s.text("absent")}
		return part{writes: []string{path}, run: func(d spec.Component, c spec.TickContext) []surface.Change {
			return changes(path, behave.ExtenderSignal(spec.String(d, path), c.Room, words))
		}}
	},
}

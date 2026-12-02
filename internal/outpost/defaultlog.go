package outpost

import (
	"log/slog"
	"sync"
)

// defaultLoggers is the process's install registry for the outpost's own
// logger (ADR-0066). Runs that overlap in one process (a test binary, or any
// embedder running more than one outpost) install and release in any order, so
// a save-and-restore pair per run cannot be right: the run that returns first
// would restore a default the later run then restores over. The registry keeps
// the default that was in place before the first install and the live loggers
// in install order, so the last run out puts the original back.
var defaultLoggers struct {
	mu       sync.Mutex
	original *slog.Logger
	live     []*slog.Logger
}

// installDefaultLogger makes logger the process default and returns the func
// that releases it. A release takes logger out of the live set; it moves the
// default only if the default is still logger, to the newest live logger left
// or, when none is, back to the one in place before the first install. A
// default someone else installed meanwhile is never replaced. Releasing twice
// is a no-op.
func installDefaultLogger(logger *slog.Logger) (release func()) {
	defaultLoggers.mu.Lock()
	defer defaultLoggers.mu.Unlock()
	if len(defaultLoggers.live) == 0 {
		defaultLoggers.original = slog.Default()
	}
	defaultLoggers.live = append(defaultLoggers.live, logger)
	slog.SetDefault(logger)

	var once sync.Once
	return func() { once.Do(func() { releaseDefaultLogger(logger) }) }
}

func releaseDefaultLogger(logger *slog.Logger) {
	defaultLoggers.mu.Lock()
	defer defaultLoggers.mu.Unlock()
	live := defaultLoggers.live
	for i, l := range live {
		if l == logger {
			live = append(live[:i:i], live[i+1:]...)
			break
		}
	}
	defaultLoggers.live = live
	if slog.Default() != logger {
		if len(live) == 0 {
			defaultLoggers.original = nil
		}
		return
	}
	if len(live) > 0 {
		slog.SetDefault(live[len(live)-1])
		return
	}
	slog.SetDefault(defaultLoggers.original)
	defaultLoggers.original = nil
}

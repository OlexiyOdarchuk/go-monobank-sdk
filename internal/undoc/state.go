package undoc

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Settings is the process-wide configuration that the public package
// undocumented stores. It is replaced whole, never changed in place.
type Settings struct {
	// Autoreport and OnReport are kept for the sender, which reads them
	// when it decides to start a send.
	Autoreport bool
	OnReport   func(*Report)
	// Logger is used where the caller gives none. Nil: slog.Default(),
	// read at the time of the log call.
	Logger *slog.Logger
}

// maxSeen bounds every set below. A process that sees more distinct
// reports than this stops looking for them: past that point the reports
// say more about the process than about the API.
const maxSeen = 1024

// hourlyCap is how many sends may start in one window of an hour.
const hourlyCap = 20

var (
	settings atomic.Pointer[Settings]
	// stopped is set once detection stops for the process: after a panic
	// in report code, or when a set is full. It is atomic so that the hot
	// path reads it without taking mu.
	stopped atomic.Bool

	// mu guards st. It is held only for lookups and inserts, never around
	// a log call, a user callback or I/O.
	mu sync.Mutex
	st state
)

type state struct {
	// warned are the keys of the warns already given: the signature and
	// the value the warn shows.
	warned map[string]struct{}
	// sent are the signatures whose send was started.
	sent   map[string]struct{}
	window window
}

// window counts the sends started since start. A window lasts an hour
// from its first send; the next send after that opens a new one.
type window struct {
	start time.Time
	count int
}

// take reports whether one more send fits the window at now, and counts
// it if so. A clock that went back opens a new window too.
func (w *window) take(now time.Time, limit int) bool {
	if w.count == 0 || now.Sub(w.start) >= time.Hour || now.Before(w.start) {
		w.start, w.count = now, 0
	}
	if w.count >= limit {
		return false
	}
	w.count++

	return true
}

// Configure replaces the settings. A nil s restores the defaults. The
// sets of reports already warned about or sent are kept: a later call
// changes what happens next, not what has happened.
func Configure(s *Settings) {
	if s != nil {
		c := *s
		s = &c
	}
	settings.Store(s)
}

// Current is the settings in force; the zero Settings when Configure was
// never called.
func Current() Settings {
	if s := settings.Load(); s != nil {
		return *s
	}

	return Settings{}
}

// Stopped reports whether detection has stopped for the process. A hook
// checks it before it does any work.
func Stopped() bool { return stopped.Load() }

// Logger is the logger a warn goes to: l when the caller has one, else
// the configured one, else slog.Default().
func Logger(l *slog.Logger) *slog.Logger {
	if l != nil {
		return l
	}
	if s := settings.Load(); s != nil && s.Logger != nil {
		return s.Logger
	}

	return slog.Default()
}

// Guard runs f, the report code of one SDK call, so that nothing in it
// can change what the call returns. A panic in f stops detection for the
// process and is logged once, at Warn, by its type only; a panic while
// logging it is dropped. When detection has stopped, f is not run. A
// runtime.Goexit in f cannot be stopped: it ends the goroutine, as it
// would without Guard.
func Guard(l *slog.Logger, f func()) {
	if stopped.Load() {
		return
	}
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		// Only the first panic is logged: others may race to here.
		if stopped.Swap(true) {
			return
		}
		logQuietly(Logger(l), slog.String("stopped", "internal error in the report code"),
			slog.String("panic", fmt.Sprintf("%T", v)))
	}()
	f()
}

// logQuietly logs a Warn and drops a panic from the logger: the SDK call
// that got here must return as if nothing happened.
func logQuietly(l *slog.Logger, attrs ...slog.Attr) {
	defer func() { _ = recover() }()
	l.LogAttrs(context.Background(), slog.LevelWarn, WarnMessage, attrs...)
}

// Notice gives the warn for rep once per process: once per signature and
// shown value, so that two unknown values of the same class and length,
// which share a signature, are each named once. The warn goes to
// Logger(l), outside mu. Call it inside [Guard].
func Notice(l *slog.Logger, rep *Report) {
	if rep == nil || stopped.Load() {
		return
	}
	key := rep.Signature() + "\x00" + rep.value
	mu.Lock()
	if _, ok := st.warned[key]; ok {
		mu.Unlock()
		return
	}
	if len(st.warned) >= maxSeen {
		first := !stopped.Swap(true)
		mu.Unlock()
		if first {
			Logger(l).LogAttrs(context.Background(), slog.LevelWarn, WarnMessage,
				slog.String("stopped", fmt.Sprintf(
					"this process has seen %d distinct reports; the SDK stops looking for more until it restarts",
					maxSeen)))
		}

		return
	}
	if st.warned == nil {
		st.warned = map[string]struct{}{}
	}
	st.warned[key] = struct{}{}
	mu.Unlock()

	attrs := append(rep.LogAttrs(), slog.String("text", rep.Warn()))
	Logger(l).LogAttrs(context.Background(), slog.LevelWarn, WarnMessage, attrs...)
}

// startSend reports whether a send of the report with signature sig may
// start at now: not sent before in this process, the sent set not full,
// and the hourly cap not reached. If so, it is marked sent and counted.
// The sender (a later step) calls it; nothing does yet.
func startSend(sig string, now time.Time) bool {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := st.sent[sig]; ok || len(st.sent) >= maxSeen {
		return false
	}
	if !st.window.take(now, hourlyCap) {
		return false
	}
	if st.sent == nil {
		st.sent = map[string]struct{}{}
	}
	st.sent[sig] = struct{}{}

	return true
}

// ResetForTests forgets the settings and every set, and starts
// detection again. Only tests call it.
func ResetForTests() {
	mu.Lock()
	st = state{}
	mu.Unlock()
	settings.Store(nil)
	stopped.Store(false)
}

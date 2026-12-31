package undoc

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Settings is the process-wide configuration that the public package
// undocumented stores. It is replaced whole, never changed in place.
type Settings struct {
	// Autoreport is the consent to send reports, and OnReport the callback
	// that gets them; [Publish] reads both.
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

// hourlyCap is how many deliveries may start in one window of an hour.
const hourlyCap = 20

var (
	settings atomic.Pointer[Settings]
	// stopped is set once detection stops for the process: after a panic
	// in report code, or when a set is full. It is atomic so that the hot
	// path reads it without taking mu.
	stopped atomic.Bool
	// started is set once a delivery has started, for the tests.
	started atomic.Bool

	// mu guards st. It is held only for lookups and inserts, never around
	// a log call, a user callback or I/O.
	mu sync.Mutex
	st state
)

type state struct {
	// warned are the keys of the warns already given: the signature and
	// the value the warn shows.
	warned map[string]struct{}
	// sent are the signatures whose send was started, and called those
	// OnReport was called with.
	sent, called map[string]struct{}
	window       window
	// outside are the payloads the report server would refuse.
	outside map[[sha256.Size]byte]struct{}
	// behaviours are what [Answer] has built a report for.
	behaviours map[answerKey]behaviour
	// crowded is when a report was last built for a behaviour that did not
	// fit in there.
	crowded time.Time
	// looks are when answers were last looked at for new fields. It has at most
	// one entry for each endpoint and model of the SDK.
	looks map[lookKey]time.Time
}

// window counts the deliveries started since start. A window lasts an hour
// from the first; the next one after that opens a new window.
type window struct {
	start time.Time
	count int
}

// take reports whether one more fits the window at now, and counts
// it if so. A clock that went back opens a new window too.
func (w *window) take(now time.Time, limit int) bool {
	if w.count == 0 || w.over(now) {
		w.start, w.count = now, 0
	}
	if w.count >= limit {
		return false
	}
	w.count++

	return true
}

func (w *window) over(now time.Time) bool {
	return !within(w.start, now, time.Hour)
}

// within reports whether a limit taken at last, which lasts for every, still
// holds at now. Parallel calls read the clock before they wait for mu, so a now
// that is less than a minute earlier counts as the same moment. An earlier one
// is a clock that went back, which opens the limit.
func within(last, now time.Time, every time.Duration) bool {
	after := now.Sub(last)

	return after > -time.Minute && after < every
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
		logQuietly(Logger(l), slog.LevelWarn, WarnMessage, slog.String("stopped", "internal error in the report code"),
			panicType(v))
	}()
	f()
}

// logQuietly logs and drops a panic from the logger: the SDK call that got
// here must return as if nothing happened, and a delivery must not end the
// program.
func logQuietly(l *slog.Logger, level slog.Level, msg string, attrs ...slog.Attr) {
	defer func() { _ = recover() }()
	l.LogAttrs(context.Background(), level, msg, attrs...)
}

// Notice gives the warn for rep once per process: once per signature and
// shown value, so that two unknown values of the same class and length,
// which share a signature, are each named once. The warn goes to
// Logger(l), outside mu. [Publish] calls it.
func Notice(l *slog.Logger, rep *Report) {
	if rep == nil || stopped.Load() {
		return
	}
	key := warnKey(rep.Signature(), rep.value)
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
	put(&st.warned, key)
	mu.Unlock()

	attrs := append(rep.LogAttrs(), slog.String("text", rep.Warn()))
	Logger(l).LogAttrs(context.Background(), slog.LevelWarn, WarnMessage, attrs...)
}

func warnKey(sig, value string) string { return sig + "\x00" + value }

// work is what is left to do for a report.
type work struct{ warn, call, send bool }

// pending says what the report with signature sig and shown value still
// needs at now under s. It only looks: [Notice] and [begin] decide.
func pending(sig, value string, now time.Time, s Settings) work {
	mu.Lock()
	defer mu.Unlock()
	_, warned := st.warned[warnKey(sig, value)]
	if capturing != nil {
		return work{warn: !warned, call: !has(st.called, sig)}
	}
	if st.window.count >= hourlyCap && !st.window.over(now) {
		return work{warn: !warned}
	}

	return work{warn: !warned, call: s.OnReport != nil && !has(st.called, sig), send: s.Autoreport && !has(st.sent, sig)}
}

// unsend takes back what begin marked: the report was not sent.
func unsend(sig string) {
	mu.Lock()
	defer mu.Unlock()
	delete(st.sent, sig)
}

// begin decides at now which deliveries of the report with signature sig
// start: call to OnReport, send to the report server. Each happens once
// per process, and together they take one place of the hourly window. What
// it allows is marked as done; what the window refuses is not.
func begin(sig string, now time.Time, call, send bool) (doCall, doSend bool) {
	mu.Lock()
	defer mu.Unlock()
	doCall = call && !has(st.called, sig)
	doSend = send && !has(st.sent, sig)
	if !doCall && !doSend || !st.window.take(now, hourlyCap) {
		return false, false
	}
	if doCall {
		put(&st.called, sig)
	}
	if doSend {
		put(&st.sent, sig)
	}

	return doCall, doSend
}

// has reports whether set has key, or can take no more: a full set counts
// as having seen everything.
func has(set map[string]struct{}, key string) bool {
	_, ok := set[key]

	return ok || len(set) >= maxSeen
}

func put(set *map[string]struct{}, key string) {
	if *set == nil {
		*set = map[string]struct{}{}
	}
	(*set)[key] = struct{}{}
}

// StateForTests is what the process has kept of the reports: the sizes of
// the sets, the deliveries of the hour, and how many reports were built.
// Only tests call it.
func StateForTests() [7]int {
	mu.Lock()
	defer mu.Unlock()

	return [...]int{
		len(st.warned), len(st.sent), len(st.called), len(st.outside), len(st.behaviours), st.window.count, int(built.Load()),
	}
}

// ResetForTests forgets the settings and every set, and starts
// detection again. Only tests call it.
func ResetForTests() {
	mu.Lock()
	st = state{}
	mu.Unlock()
	settings.Store(nil)
	stopped.Store(false)
	started.Store(false)
}

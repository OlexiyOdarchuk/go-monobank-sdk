package undoc

import "sync"

// captured is where a test of the application gets the reports.
type captured struct{ f func(*Report) }

var (
	// captureMu orders Capture and its stop.
	captureMu sync.Mutex
	// capturing is guarded by mu; nil when no capture is active.
	capturing *captured
)

// Capture is for monobanktest. Until stop, every report goes to the
// OnReport that configure sets, once per signature, on the goroutine that
// noticed the behaviour and without the limits; the application's own
// OnReport is not called and nothing is sent.
//
// configure's other settings are dropped: the application's are back when
// Capture returns. The reports already seen are put aside, as in a new
// process, and stop brings them back. ok is false, and configure does not
// run, while another capture is active.
func Capture(configure func()) (stop func(), ok bool) {
	captureMu.Lock()
	defer captureMu.Unlock()
	mu.Lock()
	active := capturing != nil
	mu.Unlock()
	if active {
		return nil, false
	}
	old := settings.Swap(nil)
	configure()
	c := &captured{Current().OnReport}
	settings.Store(old)

	mu.Lock()
	defer mu.Unlock()
	seen, wasStopped := st, stopped.Load()
	st, capturing = state{}, c
	stopped.Store(false)

	return func() {
		captureMu.Lock()
		defer captureMu.Unlock()
		mu.Lock()
		defer mu.Unlock()
		if capturing != c {
			return
		}
		st, capturing = seen, nil
		stopped.Store(wasStopped)
	}, true
}

// capture gives rep to the active capture and reports whether there is one.
func capture(rep *Report) bool {
	mu.Lock()
	c := capturing
	first := c != nil && c.f != nil && !has(st.called, rep.Signature())
	if first {
		put(&st.called, rep.Signature())
	}
	mu.Unlock()
	if first {
		c.f(rep)
	}

	return c != nil
}

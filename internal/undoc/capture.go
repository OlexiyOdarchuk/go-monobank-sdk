package undoc

// captured is where a test of the application gets the reports.
type captured struct{ f func(*Report) }

// capturing is guarded by mu; nil when no capture is active.
var capturing *captured

// Public turns a report into an undocumented.Report, for monobanktest. The
// package undocumented sets it.
var Public func(*Report) any

// Capture is for monobanktest. Until stop, f gets every report, once per
// signature, on the goroutine that noticed the behaviour and without the
// limits; the application's OnReport is not called and nothing is sent. The
// settings are not touched. The reports already seen are put aside, as in
// a new process, and stop brings them back. ok is false while another
// capture is active.
func Capture(f func(*Report)) (stop func(), ok bool) {
	c := &captured{f}
	mu.Lock()
	defer mu.Unlock()
	if capturing != nil {
		return nil, false
	}
	seen, wasStopped := st, stopped.Load()
	st, capturing = state{}, c
	stopped.Store(false)

	return func() {
		mu.Lock()
		defer mu.Unlock()
		if capturing != c {
			return
		}
		st, capturing = seen, nil
		stopped.Store(wasStopped)
	}, true
}

func isCapturing() bool {
	mu.Lock()
	defer mu.Unlock()

	return capturing != nil
}

// capture gives rep to the active capture and reports whether there is one.
func capture(rep *Report) bool {
	mu.Lock()
	c := capturing
	first := c != nil && !has(st.called, rep.Signature())
	if first {
		put(&st.called, rep.Signature())
	}
	mu.Unlock()
	if first {
		c.f(rep)
	}

	return c != nil
}

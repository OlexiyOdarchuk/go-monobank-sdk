package relay

import (
	"sync"
	"time"
)

// Limits on the GETs that validate a URL before it is registered: each is
// a request to a host the caller chose.
const (
	maxChecks          = 16 // in flight in the whole relay
	maxChecksPerWindow = 10 // started for one owner
	checkWindow        = time.Minute
)

// checkLimiter counts validation GETs per owner of targets. An owner has
// at most one in flight. One that is refused is not counted.
type checkLimiter struct {
	mu       sync.Mutex
	inFlight int
	// owners holds those with a GET in flight or started within the
	// window.
	owners map[string]*ownerChecks
}

type ownerChecks struct {
	busy   bool
	starts []time.Time // within the window, oldest first
}

// begin starts a GET for owner, ended with end. When a limit is reached it
// returns false and how long to wait.
func (l *checkLimiter) begin(owner string, now time.Time) (wait time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, o := range l.owners {
		for len(o.starts) > 0 && now.Sub(o.starts[0]) >= checkWindow {
			o.starts = o.starts[1:]
		}
		if !o.busy && len(o.starts) == 0 {
			delete(l.owners, id)
		}
	}
	o := l.owners[owner]
	if o == nil {
		o = &ownerChecks{}
	}
	if o.busy || l.inFlight >= maxChecks {
		return deliveryTimeout, false // the longest a GET takes
	}
	if len(o.starts) >= maxChecksPerWindow {
		return o.starts[0].Add(checkWindow).Sub(now), false
	}
	if l.owners == nil {
		l.owners = make(map[string]*ownerChecks)
	}
	l.owners[owner] = o
	o.busy = true
	o.starts = append(o.starts, now)
	l.inFlight++

	return 0, true
}

func (l *checkLimiter) end(owner string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.inFlight--
	l.owners[owner].busy = false
}

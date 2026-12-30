package relay

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// mailboxIdle is how long a mailbox is kept without a pull.
	mailboxIdle = 24 * time.Hour
	// defaultMaxPullBytes is APIOptions.MaxPullBytes unless it says
	// otherwise.
	defaultMaxPullBytes = 64 << 20
)

// cursor is a place in a mailbox, "<epoch>.<seq>" on the wire. No mailbox
// has the epoch "", so the zero cursor acknowledges nothing: it stands for
// a pull without one.
type cursor struct {
	epoch string
	seq   uint64
}

// parseCursor reads a cursor: an epoch of 16 characters of [a-z2-7], a dot
// and a decimal number of 64 bits with no sign and no leading zeros.
func parseCursor(s string) (cursor, bool) {
	epoch, num, _ := strings.Cut(s, ".")
	if !validTargetID(epoch) || (len(num) > 1 && num[0] == '0') {
		return cursor{}, false
	}
	// In base 10 ParseUint takes digits only.
	seq, err := strconv.ParseUint(num, 10, 64)
	if err != nil {
		return cursor{}, false
	}

	return cursor{epoch: epoch, seq: seq}, true
}

func (c cursor) String() string { return c.epoch + "." + strconv.FormatUint(c.seq, 10) }

type pullKind int

const (
	// pullEvent is the next event.
	pullEvent pullKind = iota + 1
	// pullEmpty is a mailbox with nothing to answer.
	pullEmpty
	// pullAhead is a cursor above the last number the mailbox gave out.
	pullAhead
	// pullGone is a mailbox that was removed since the pull began, or a key
	// whose revocation began before the pull looked.
	pullGone
	// pullStopped is a relay that is shutting down.
	pullStopped
)

// pulled is what one look at a mailbox found.
type pulled struct {
	kind pullKind
	// cursor is that of the event, or for pullEmpty the one that
	// acknowledges everything the mailbox had so far.
	cursor cursor
	fwd    *forward // only with pullEvent
}

// Why a mailbox lost events.
const (
	whyFull    = "the mailbox holds 1024 events"
	whyBytes   = "the mailboxes reached MaxPullBytes"
	whyScope   = "the key's scope no longer lets them through"
	whyIdle    = "no pull for 24 h, the mailbox was removed"
	whyKeyGone = "the key was revoked or expired"
	whyStopped = "not pulled before Shutdown"
)

// mailLoss is how many events the mailbox of a key lost at once.
type mailLoss struct {
	key string
	n   int
	why string
}

// err is what OnError gets: nothing of the events.
func (l mailLoss) err() error {
	return fmt.Errorf("relay: events dropped from the mailbox of key %s: %d (%s)", l.key, l.n, l.why)
}

// mailEvent is an event in a mailbox under its number.
type mailEvent struct {
	seq uint64
	fwd *forward
}

// mailbox holds the events of one key until a pull acknowledges them.
type mailbox struct {
	epoch  string
	last   uint64      // the last number given to an event; 0 before the first
	events []mailEvent // oldest first
	// bytes is the size of the bodies in events, those other mailboxes
	// hold too included.
	bytes    int64
	lastPull time.Time
	// busy is whether a pull of the key is in progress.
	busy bool
	// wake tells the pull in progress to look again. It has room for one
	// signal, so one sent between a look and the wait is not lost.
	wake chan struct{}
}

func (b *mailbox) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

// mailboxes are the mailboxes of the keys that pull, in memory only. It
// does no I/O and reads no clock. Its lock is taken last: nothing is called
// under it but the filter that step gets.
type mailboxes struct {
	maxBytes int64
	// maxEvents is maxQueued; less only in tests.
	maxEvents int

	mu    sync.Mutex
	boxes map[string]*mailbox // by key id
	// holders counts the mailboxes that hold an event, and bytes is the
	// size of the bodies of these events, each counted once.
	holders map[*forward]int
	bytes   int64
	// stopped keeps new mailboxes from being made; there are none then.
	stopped bool
}

func newMailboxes(maxBytes int64) *mailboxes {
	return &mailboxes{
		maxBytes:  maxBytes,
		maxEvents: maxQueued,
		boxes:     make(map[string]*mailbox),
		holders:   make(map[*forward]int),
	}
}

// keys returns the ids of the keys that have a mailbox, in order.
func (m *mailboxes) keys() []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	return slices.Sorted(maps.Keys(m.boxes))
}

// resume wakes an existing pull after a failed revocation, even if it
// already consumed the notification for the new event.
func (m *mailboxes) resume(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b := m.boxes[id]; b != nil {
		b.signal()
	}
}

// add puts f in b under the next number. m.mu is held.
func (m *mailboxes) add(b *mailbox, f *forward) {
	b.last++
	b.events = append(b.events, mailEvent{seq: b.last, fwd: f})
	b.bytes += int64(len(f.body))
	if m.holders[f] == 0 {
		m.bytes += int64(len(f.body))
	}
	m.holders[f]++
}

// dropOldest takes the oldest event out of b, which has one. m.mu is held.
func (m *mailboxes) dropOldest(b *mailbox) {
	f := b.events[0].fwd
	b.events[0] = mailEvent{} // the array lives on
	b.events = b.events[1:]
	b.bytes -= int64(len(f.body))
	m.holders[f]--
	if m.holders[f] == 0 {
		delete(m.holders, f)
		m.bytes -= int64(len(f.body))
	}
}

// remove removes the mailbox of key, if there is one, and wakes its pull.
// m.mu is held.
func (m *mailboxes) remove(key, why string) []mailLoss {
	b := m.boxes[key]
	if b == nil {
		return nil
	}
	n := len(b.events)
	for len(b.events) > 0 {
		m.dropOldest(b)
	}
	delete(m.boxes, key)
	b.signal()

	return losses(map[string]int{key: n}, why)
}

// losses lists n by key, in order, without the zeros.
func losses(n map[string]int, why string) []mailLoss {
	var out []mailLoss
	for _, key := range slices.Sorted(maps.Keys(n)) {
		if n[key] > 0 {
			out = append(out, mailLoss{key: key, n: n[key], why: why})
		}
	}

	return out
}

// dropIdle is tidy without m.mu held.
func (m *mailboxes) dropIdle(now time.Time) []mailLoss {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.tidy(now)
}

// tidy removes the mailboxes without a pull for mailboxIdle. m.mu is held.
func (m *mailboxes) tidy(now time.Time) []mailLoss {
	var lost []mailLoss
	for _, key := range slices.Sorted(maps.Keys(m.boxes)) {
		if b := m.boxes[key]; !b.busy && now.Sub(b.lastPull) >= mailboxIdle {
			lost = append(lost, m.remove(key, whyIdle)...)
		}
	}

	return lost
}

// largest is the key whose mailbox has the most bytes, the first by id of
// equal ones. m.mu is held.
func (m *mailboxes) largest() string {
	return slices.MaxFunc(slices.Collect(maps.Keys(m.boxes)), func(x, y string) int {
		return cmp.Or(cmp.Compare(m.boxes[x].bytes, m.boxes[y].bytes), strings.Compare(y, x))
	})
}

// push puts f in the mailboxes of those of keys that have one and wakes
// their pulls. It returns what was dropped, for the caller to report.
func (m *mailboxes) push(keys []string, f *forward, now time.Time) []mailLoss {
	m.mu.Lock()
	defer m.mu.Unlock()
	lost := m.tidy(now)
	full, capped := make(map[string]int), make(map[string]int)
	for _, key := range keys {
		b := m.boxes[key]
		if b == nil {
			continue
		}
		m.add(b, f)
		if len(b.events) > m.maxEvents {
			m.dropOldest(b)
			full[key]++
		}
		b.signal()
	}
	// Dropping a body that another mailbox holds too frees nothing; the
	// next largest is then asked.
	for m.bytes > m.maxBytes {
		key := m.largest()
		m.dropOldest(m.boxes[key])
		capped[key]++
	}

	return append(append(lost, losses(full, whyFull)...), losses(capped, whyBytes)...)
}

// errPullBusy and errMailStopped are why a pull does not begin.
var (
	errPullBusy    = errors.New("relay: the key has a pull in progress")
	errMailStopped = errors.New("relay: the mailboxes are stopped")
)

// pullTurn is a pull in progress: no other of its key begins before end.
type pullTurn struct {
	m   *mailboxes
	key string
	// box is the mailbox the pull began on: one made for the key after its
	// removal is not this pull's.
	box *mailbox
	// empty is the cursor of the last look that found nothing, zero before
	// one. Every event since then is above it, also one dropped meanwhile.
	empty cursor
}

// begin starts a pull of key, making its mailbox if it has none;
// newEpoch is called only then. Whatever the error, the losses are for the
// caller to report.
func (m *mailboxes) begin(key string, now time.Time, newEpoch func() string) (*pullTurn, []mailLoss, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopped {
		return nil, nil, errMailStopped
	}
	lost := m.tidy(now)
	b := m.boxes[key]
	if b == nil {
		b = &mailbox{epoch: newEpoch(), wake: make(chan struct{}, 1)}
		m.boxes[key] = b
	}
	if b.busy {
		return nil, lost, errPullBusy
	}
	b.busy, b.lastPull = true, now

	return &pullTurn{m: m, key: key, box: b}, lost, nil
}

// end gives the key's turn back.
func (p *pullTurn) end() {
	p.m.mu.Lock()
	p.box.busy = false
	p.m.mu.Unlock()
}

// wake gets a signal when step may find something else than before.
func (p *pullTurn) wake() <-chan struct{} { return p.box.wake }

// step acknowledges the events up to after and looks for the next one.
// Those that do not pass are dropped on the way. It can be called again
// with the same cursor.
func (p *pullTurn) step(after cursor, now time.Time, passes func(*forward) bool) (pulled, []mailLoss) {
	m, b := p.m, p.box
	m.mu.Lock()
	defer m.mu.Unlock()
	if ended := p.acknowledge(after, now); ended != 0 {
		return pulled{kind: ended}, nil
	}
	skipped := 0
	for len(b.events) > 0 && !passes(b.events[0].fwd) {
		m.dropOldest(b)
		skipped++
	}
	lost := losses(map[string]int{p.key: skipped}, whyScope)
	if len(b.events) == 0 {
		p.empty = cursor{epoch: b.epoch, seq: b.last}

		return pulled{kind: pullEmpty, cursor: p.empty}, lost
	}
	e := b.events[0]

	return pulled{kind: pullEvent, cursor: cursor{epoch: b.epoch, seq: e.seq}, fwd: e.fwd}, lost
}

// withhold is step while the events are held back: it finds none. The
// cursor of the result is that of the last look before, so a later pull
// with it gets the events that came since, and sees a gap in the numbers
// if some of them were dropped. A pull that has not looked yet ends, as a
// new one does.
func (p *pullTurn) withhold(now time.Time) pulled {
	p.m.mu.Lock()
	defer p.m.mu.Unlock()
	if ended := p.acknowledge(cursor{}, now); ended != 0 {
		return pulled{kind: ended}
	}
	if p.empty == (cursor{}) {
		return pulled{kind: pullGone}
	}

	return pulled{kind: pullEmpty, cursor: p.empty}
}

// acknowledge drops the events up to after. It returns why the pull ends
// without looking for the next one, or 0. m.mu is held.
func (p *pullTurn) acknowledge(after cursor, now time.Time) pullKind {
	m, b := p.m, p.box
	if m.stopped {
		return pullStopped
	}
	if m.boxes[p.key] != b {
		return pullGone
	}
	b.lastPull = now
	if after.epoch == b.epoch {
		if after.seq > b.last {
			return pullAhead
		}
		for len(b.events) > 0 && b.events[0].seq <= after.seq {
			m.dropOldest(b)
		}
	}

	return 0
}

// forget removes the mailbox of a key that is gone, which ends its pull.
func (m *mailboxes) forget(key string) []mailLoss {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.remove(key, whyKeyGone)
}

// stop removes every mailbox for good, which ends the pulls.
func (m *mailboxes) stop() []mailLoss {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopped = true
	var lost []mailLoss
	for _, key := range slices.Sorted(maps.Keys(m.boxes)) {
		lost = append(lost, m.remove(key, whyStopped)...)
	}

	return lost
}

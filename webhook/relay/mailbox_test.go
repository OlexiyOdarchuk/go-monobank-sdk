package relay

import (
	"cmp"
	"fmt"
	"maps"
	"math"
	"math/big"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	epoch1 = "aaaaaaaaaaaaaaaa"
	epoch2 = "bbbbbbbbbbbbbbbb"
	key1   = "abcdefgh22"
	key2   = "abcdefgh33"
	key3   = "abcdefgh44"
)

// t0 is a time to count from: the mailboxes never read a clock.
var t0 = time.Unix(1_800_000_000, 0)

func fwd(body string) *forward { return &forward{body: []byte(body)} }

func epochOf(e string) func() string { return func() string { return e } }

// noEpoch fails the test when a mailbox is made where one should exist.
func noEpoch(t *testing.T) func() string {
	t.Helper()

	return func() string {
		t.Error("an epoch was drawn for a mailbox that exists")

		return epoch2
	}
}

func allPass(*forward) bool { return true }

// opened makes the mailbox of key with the given epoch.
func opened(t *testing.T, m *mailboxes, key, epoch string) {
	t.Helper()
	turn, lost, err := m.begin(key, t0, epochOf(epoch))
	require.NoError(t, err)
	require.Empty(t, lost)
	turn.end()
}

// look is one pull without a wait.
func look(t *testing.T, m *mailboxes, key string, after cursor, now time.Time) pulled {
	t.Helper()
	turn, _, err := m.begin(key, now, noEpoch(t))
	require.NoError(t, err)
	defer turn.end()
	got, skipped := turn.step(after, now, allPass)
	assert.Empty(t, skipped)

	return got
}

func TestCursorGrammar(t *testing.T) {
	for text, want := range map[string]cursor{
		"aaaaaaaaaaaaaaaa.0":                    {epoch: epoch1},
		"aaaaaaaaaaaaaaaa.7":                    {epoch: epoch1, seq: 7},
		"aaaaaaaaaaaaaaaa.10":                   {epoch: epoch1, seq: 10},
		"abcdefgh234567yz.18446744073709551615": {epoch: "abcdefgh234567yz", seq: math.MaxUint64},
	} {
		got, ok := parseCursor(text)
		assert.True(t, ok, text)
		assert.Equal(t, want, got)
		assert.Equal(t, text, want.String())
	}
	for _, text := range []string{
		"", ".", "0", epoch1, epoch1 + ".", "." + "0", epoch1 + "0",
		epoch1 + ".00", epoch1 + ".01", epoch1 + ".+1", epoch1 + ".-1", epoch1 + ".-0",
		epoch1 + ".1.2", epoch1 + "..1", epoch1 + ". 1", epoch1 + ".1 ", " " + epoch1 + ".1",
		epoch1 + ".1_0", epoch1 + ".0x1", epoch1 + ".1e1", epoch1 + ".١",
		epoch1 + ".18446744073709551616",
		epoch1 + ".99999999999999999999999999",
		epoch1[1:] + ".1", epoch1 + "a.1",
		strings.ToUpper(epoch1) + ".1",
		"aaaaaaaaaaaaaaa1.1", "aaaaaaaaaaaaaaa8.1", "aaaaaaa-aaaaaaaa.1", "aaaaaaaaaaaaaaé.1",
	} {
		_, ok := parseCursor(text)
		assert.False(t, ok, "%q", text)
	}
}

var cursorForm = regexp.MustCompile(`\A[a-z2-7]{16}\.(0|[1-9][0-9]*)\z`)

// A cursor is read exactly when it has the form of the wire and its number
// fits 64 bits, and is written back as it was.
func FuzzParseCursor(f *testing.F) {
	for _, s := range []string{
		"", epoch1 + ".0", epoch1 + ".01", epoch1 + ".18446744073709551615",
		epoch1 + ".18446744073709551616", epoch1 + ".+1", "a.b.c",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		want := cursorForm.MatchString(s)
		if want {
			n, ok := new(big.Int).SetString(s[17:], 10)
			want = ok && n.IsUint64()
		}
		c, ok := parseCursor(s)
		if ok != want {
			t.Fatalf("parseCursor(%q): %v, want %v", s, ok, want)
		}
		if ok && c.String() != s {
			t.Fatalf("%q is written back as %q", s, c)
		}
	})
}

// lostTo is what m drops when f is put in the mailboxes of keys.
func lostTo(m *mailboxes, keys []string, f *forward, now time.Time) []mailLoss {
	_, lost := m.push(keys, f, now)

	return lost
}

func TestMailboxStartsAtTheFirstPull(t *testing.T) {
	m := newMailboxes(1 << 20)
	assert.Empty(t, lostTo(m, []string{key1}, fwd("before"), t0))
	assert.Empty(t, m.keys())
	turn, _, err := m.begin(key1, t0, epochOf(epoch1))
	require.NoError(t, err)
	got, _ := turn.step(cursor{}, t0, allPass)
	assert.Equal(t, pulled{kind: pullEmpty, cursor: cursor{epoch: epoch1}}, got,
		"nothing from before the first pull")
	assert.Equal(t, []string{key1}, m.keys())
}

func TestEventStaysUntilALaterCursor(t *testing.T) {
	m := newMailboxes(1 << 20)
	opened(t, m, key1, epoch1)
	one, two := fwd("one"), fwd("two")
	m.push([]string{key1}, one, t0)
	m.push([]string{key1}, two, t0)
	first := pulled{kind: pullEvent, cursor: cursor{epoch1, 1}, fwd: one}
	second := pulled{kind: pullEvent, cursor: cursor{epoch1, 2}, fwd: two}
	assert.Equal(t, first, look(t, m, key1, cursor{}, t0))
	assert.Equal(t, first, look(t, m, key1, cursor{}, t0), "asked again")
	assert.Equal(t, first, look(t, m, key1, cursor{epoch1, 0}, t0))
	assert.Equal(t, second, look(t, m, key1, cursor{epoch1, 1}, t0))
	assert.Equal(t, second, look(t, m, key1, cursor{}, t0), "one is acknowledged for good")
	assert.Equal(t, second, look(t, m, key1, cursor{epoch1, 0}, t0), "an older cursor brings nothing back")
	assert.Equal(t, pulled{kind: pullAhead}, look(t, m, key1, cursor{epoch1, 3}, t0))
	assert.Equal(t, second, look(t, m, key1, cursor{epoch1, 1}, t0), "a cursor ahead acknowledges nothing")
	assert.Equal(t, pulled{kind: pullEmpty, cursor: cursor{epoch1, 2}}, look(t, m, key1, cursor{epoch1, 2}, t0))
	assert.Equal(t, pulled{kind: pullEmpty, cursor: cursor{epoch1, 2}}, look(t, m, key1, cursor{}, t0))
	assert.Zero(t, m.bytes)
	assert.Empty(t, m.holders)
}

func TestAnotherEpochAcknowledgesNothing(t *testing.T) {
	m := newMailboxes(1 << 20)
	opened(t, m, key1, epoch1)
	one := fwd("one")
	m.push([]string{key1}, one, t0)
	assert.Equal(t, pulled{kind: pullEvent, cursor: cursor{epoch1, 1}, fwd: one},
		look(t, m, key1, cursor{epoch2, 99}, t0))
}

func TestOnePullPerKeyAtATime(t *testing.T) {
	m := newMailboxes(1 << 20)
	turn, _, err := m.begin(key1, t0, epochOf(epoch1))
	require.NoError(t, err)
	_, _, err = m.begin(key1, t0, noEpoch(t))
	require.ErrorIs(t, err, errPullBusy)
	other, _, err := m.begin(key2, t0, epochOf(epoch2))
	require.NoError(t, err, "another key")
	other.end()
	turn.end()
	turn, _, err = m.begin(key1, t0, noEpoch(t))
	require.NoError(t, err)
	turn.end()
}

func TestPushSignalsAWaitingPullOnce(t *testing.T) {
	m := newMailboxes(1 << 20)
	turn, _, err := m.begin(key1, t0, epochOf(epoch1))
	require.NoError(t, err)
	m.push([]string{key2}, fwd("another key's"), t0)
	assert.Empty(t, turn.wake())
	m.push([]string{key1}, fwd("one"), t0)
	m.push([]string{key1}, fwd("two"), t0)
	assert.Len(t, turn.wake(), 1)
}

func TestPast1024EventsTheOldestIsDropped(t *testing.T) {
	m := newMailboxes(1 << 20)
	opened(t, m, key1, epoch1)
	for i := range 1024 {
		require.Empty(t, lostTo(m, []string{key1}, fwd(fmt.Sprint(i+1)), t0))
	}
	for i := range 2 {
		assert.Equal(t, []mailLoss{{key: key1, n: 1, why: whyFull}},
			lostTo(m, []string{key1}, fwd(fmt.Sprint(i+1025)), t0))
	}
	got := look(t, m, key1, cursor{epoch1, 0}, t0)
	assert.Equal(t, cursor{epoch1, 3}, got.cursor)
	assert.Equal(t, "3", string(got.fwd.body))
}

func TestByteCapTakesFromTheLargestMailbox(t *testing.T) {
	m := newMailboxes(10)
	opened(t, m, key1, epoch1)
	opened(t, m, key2, epoch2)
	assert.Empty(t, lostTo(m, []string{key1, key2}, fwd("abcd"), t0))
	assert.Equal(t, int64(4), m.bytes, "a shared body counts once")
	assert.Empty(t, lostTo(m, []string{key1}, fwd("efgh"), t0))
	assert.Equal(t, int64(8), m.bytes)
	// 11 bytes. key1 holds the most, 8, and loses the shared body: that
	// frees nothing. Then key2 holds the most, 7, and loses it too.
	assert.Equal(t, []mailLoss{{key1, 1, whyBytes}, {key2, 1, whyBytes}}, lostTo(m, []string{key2}, fwd("ijk"), t0))
	assert.Equal(t, int64(7), m.bytes)
	assert.Equal(t, "efgh", string(look(t, m, key1, cursor{}, t0).fwd.body))
	assert.Equal(t, "ijk", string(look(t, m, key2, cursor{}, t0).fwd.body))
}

func TestByteCapIsReachedNotPassed(t *testing.T) {
	m := newMailboxes(10)
	opened(t, m, key1, epoch1)
	assert.Empty(t, lostTo(m, []string{key1}, fwd("0123456789"), t0), "exactly the cap")
	assert.Equal(t, []mailLoss{{key1, 1, whyBytes}}, lostTo(m, []string{key1}, fwd("x"), t0))
	// Larger than the cap: the older event goes first, then the event.
	assert.Equal(t, []mailLoss{{key1, 2, whyBytes}}, lostTo(m, []string{key1}, fwd("0123456789a"), t0))
	assert.Equal(t, pulled{kind: pullEmpty, cursor: cursor{epoch1, 3}}, look(t, m, key1, cursor{epoch1, 0}, t0),
		"the cursor shows that events were dropped")
}

func TestEventsOutOfScopeAreDroppedAtThePull(t *testing.T) {
	m := newMailboxes(1 << 20)
	turn, _, err := m.begin(key1, t0, epochOf(epoch1))
	require.NoError(t, err)
	yes := fwd("yes")
	for _, f := range []*forward{fwd("no"), fwd("no"), yes, fwd("no")} {
		m.push([]string{key1}, f, t0)
	}
	pass := func(f *forward) bool { return string(f.body) == "yes" }
	got, lost := turn.step(cursor{}, t0, pass)
	assert.Equal(t, pulled{kind: pullEvent, cursor: cursor{epoch1, 3}, fwd: yes}, got)
	assert.Equal(t, []mailLoss{{key1, 2, whyScope}}, lost)
	got, lost = turn.step(cursor{epoch1, 3}, t0, pass)
	assert.Equal(t, pulled{kind: pullEmpty, cursor: cursor{epoch1, 4}}, got)
	assert.Equal(t, []mailLoss{{key1, 1, whyScope}}, lost)
	assert.Zero(t, m.bytes)
}

func TestMailboxIdleForADayIsRemoved(t *testing.T) {
	const day = 24 * time.Hour
	m := newMailboxes(1 << 20)
	opened(t, m, key1, epoch1)
	m.push([]string{key1}, fwd("one"), t0)

	later := t0.Add(day - 1)
	assert.Equal(t, uint64(1), look(t, m, key1, cursor{}, later).cursor.seq, "not a day yet; the pull starts it anew")
	assert.Empty(t, lostTo(m, []string{key1}, fwd("two"), later.Add(day-1)))
	assert.Equal(t, []mailLoss{{key1, 2, whyIdle}}, lostTo(m, []string{key1}, fwd("three"), later.Add(day)))
	assert.Empty(t, m.keys())
	assert.Zero(t, m.bytes)

	turn, _, err := m.begin(key1, later.Add(day), epochOf(epoch2))
	require.NoError(t, err)
	got, _ := turn.step(cursor{epoch1, 1}, later.Add(day), allPass)
	assert.Equal(t, pulled{kind: pullEmpty, cursor: cursor{epoch: epoch2}}, got)

	// A waiting pull keeps its mailbox, whatever the clock says.
	assert.Empty(t, lostTo(m, nil, fwd("x"), later.Add(3*day)))
	assert.Equal(t, []string{key1}, m.keys())
	turn.end()

	// A pull of one key removes another's idle mailbox, and its own.
	turn, _, err = m.begin(key2, later.Add(day), epochOf(epoch1))
	require.NoError(t, err)
	turn.end()
	assert.Empty(t, lostTo(m, []string{key1, key2}, fwd("x"), later.Add(day)))
	_, lost, err := m.begin(key2, later.Add(9*day), epochOf(epoch2))
	require.NoError(t, err)
	assert.Equal(t, []mailLoss{{key1, 1, whyIdle}, {key2, 1, whyIdle}}, lost)
	assert.Equal(t, []string{key2}, m.keys())
}

func TestForgottenMailboxEndsItsPull(t *testing.T) {
	m := newMailboxes(1 << 20)
	turn, _, err := m.begin(key1, t0, epochOf(epoch1))
	require.NoError(t, err)
	m.push([]string{key1}, fwd("one"), t0)
	<-turn.wake()
	assert.Equal(t, []mailLoss{{key1, 1, whyKeyGone}}, m.forget(key1))
	assert.Len(t, turn.wake(), 1)
	got, _ := turn.step(cursor{}, t0, allPass)
	assert.Equal(t, pulled{kind: pullGone}, got)
	assert.Empty(t, m.forget(key1))
	assert.Zero(t, m.bytes)

	// Another mailbox of the key is not the old pull's, nor freed by it.
	again, _, err := m.begin(key1, t0, epochOf(epoch2))
	require.NoError(t, err)
	got, _ = turn.step(cursor{}, t0, allPass)
	assert.Equal(t, pulled{kind: pullGone}, got)
	turn.end()
	_, _, err = m.begin(key1, t0, noEpoch(t))
	require.ErrorIs(t, err, errPullBusy)
	again.end()
}

func TestStopEndsEveryPullForGood(t *testing.T) {
	m := newMailboxes(1 << 20)
	turn, _, err := m.begin(key1, t0, epochOf(epoch1))
	require.NoError(t, err)
	opened(t, m, key2, epoch2)
	opened(t, m, key3, epoch2)
	m.push([]string{key1, key3}, fwd("one"), t0)
	<-turn.wake()
	assert.Equal(t, []mailLoss{{key1, 1, whyStopped}, {key3, 1, whyStopped}}, m.stop())
	assert.Len(t, turn.wake(), 1)
	got, _ := turn.step(cursor{}, t0, allPass)
	assert.Equal(t, pulled{kind: pullStopped}, got)
	turn.end()
	_, _, err = m.begin(key1, t0, noEpoch(t))
	require.ErrorIs(t, err, errMailStopped)
	assert.Empty(t, lostTo(m, []string{key1}, fwd("late"), t0))
	assert.Empty(t, m.stop())
	assert.Empty(t, m.keys())
	assert.Zero(t, m.bytes)
}

func TestMailLossIsReportedWithoutTheEvent(t *testing.T) {
	assert.EqualError(t, mailLoss{key1, 3, whyFull}.err(),
		"relay: events dropped from the mailbox of key abcdefgh22: 3 (the mailbox holds 1024 events)")
	for _, why := range []string{whyFull, whyBytes, whyScope, whyIdle, whyKeyGone, whyStopped} {
		assert.NotEmpty(t, why)
	}
}

// mailModel is the rules of the mailboxes written the slow way: every
// count is made from the events themselves.
type mailModel struct {
	maxBytes, maxEvents int
	boxes               map[string]*modelBox
	stopped             bool
}

type modelBox struct {
	epoch    string
	last     uint64
	events   []mailEvent
	lastPull time.Time
	busy     bool
}

func (b *modelBox) size() (n int) {
	for _, e := range b.events {
		n += len(e.fwd.body)
	}

	return n
}

func (m *mailModel) total() (n int) {
	seen := map[*forward]bool{}
	for _, b := range m.boxes {
		for _, e := range b.events {
			if !seen[e.fwd] {
				seen[e.fwd] = true
				n += len(e.fwd.body)
			}
		}
	}

	return n
}

// lossList sorts what was lost the way the mailboxes report it.
func lossList(lost map[string]int, why string) []mailLoss {
	var out []mailLoss
	for _, k := range slices.Sorted(maps.Keys(lost)) {
		if lost[k] > 0 {
			out = append(out, mailLoss{k, lost[k], why})
		}
	}

	return out
}

func (m *mailModel) tidy(now time.Time) []mailLoss {
	lost := map[string]int{}
	for k, b := range m.boxes {
		if !b.busy && now.Sub(b.lastPull) >= 24*time.Hour {
			lost[k] = len(b.events)
			delete(m.boxes, k)
		}
	}

	return lossList(lost, whyIdle)
}

func (m *mailModel) push(keys []string, f *forward, now time.Time) []mailLoss {
	if m.stopped {
		return nil
	}
	out := m.tidy(now)
	full, capped := map[string]int{}, map[string]int{}
	for _, k := range keys {
		if b := m.boxes[k]; b != nil {
			b.last++
			b.events = append(b.events, mailEvent{b.last, f})
			if len(b.events) > m.maxEvents {
				b.events = b.events[1:]
				full[k]++
			}
		}
	}
	for m.total() > m.maxBytes {
		largest := slices.MaxFunc(slices.Collect(maps.Keys(m.boxes)), func(x, y string) int {
			return cmp.Or(m.boxes[x].size()-m.boxes[y].size(), strings.Compare(y, x))
		})
		m.boxes[largest].events = m.boxes[largest].events[1:]
		capped[largest]++
	}

	return append(append(out, lossList(full, whyFull)...), lossList(capped, whyBytes)...)
}

// checkMail compares the mailboxes with the model, and the counts they
// keep with counts made anew.
func checkMail(t *testing.T, m *mailboxes, model *mailModel) {
	t.Helper()
	require.Len(t, m.boxes, len(model.boxes))
	holders := map[*forward]int{}
	for k, want := range model.boxes {
		got := m.boxes[k]
		require.NotNil(t, got)
		require.Equal(t, want.epoch, got.epoch)
		require.Equal(t, want.last, got.last)
		require.Equal(t, want.busy, got.busy)
		require.Equal(t, int64(want.size()), got.bytes)
		require.True(t, slices.Equal(want.events, got.events))
		for _, e := range got.events {
			holders[e.fwd]++
		}
	}
	require.True(t, maps.Equal(holders, m.holders), "how many mailboxes hold each body")
	require.Equal(t, int64(model.total()), m.bytes)
}

func TestMailboxesFollowTheModel(t *testing.T) {
	kinds := map[pullKind]int{}
	reasons := map[string]int{}
	for seed := range uint64(120) {
		r := rand.New(rand.NewPCG(seed, 461))
		model := &mailModel{maxBytes: 1 + r.IntN(80), maxEvents: 1 + r.IntN(6), boxes: map[string]*modelBox{}}
		m := newMailboxes(int64(model.maxBytes))
		m.maxEvents = model.maxEvents
		now, epochs := t0, 0
		turns := map[string]*pullTurn{}
		keys := []string{key1, key2, key3}
		note := func(want, got []mailLoss) {
			require.Equal(t, want, got, "seed %d", seed)
			for _, l := range got {
				reasons[l.why]++
			}
		}
		for range 120 {
			now = now.Add(time.Duration(r.IntN(3)) * time.Minute)
			key := keys[r.IntN(len(keys))]
			switch op := r.IntN(100); {
			case op < 45: // push
				to := slices.DeleteFunc(slices.Clone(keys), func(string) bool { return r.IntN(2) == 0 })
				f := fwd(strings.Repeat("x", r.IntN(30)))
				note(model.push(to, f, now), lostTo(m, to, f, now))
				require.LessOrEqual(t, m.bytes, m.maxBytes)
			case op < 88: // pull
				turn := turns[key]
				if turn == nil {
					var lost []mailLoss
					var err error
					drawn := epochs
					turn, lost, err = m.begin(key, now, func() string { epochs++; return encodeTargetID([]byte(fmt.Sprintf("%010d", epochs))) })
					if model.stopped {
						require.ErrorIs(t, err, errMailStopped)
						require.Equal(t, drawn, epochs)

						continue
					}
					require.NoError(t, err)
					note(model.tidy(now), lost)
					b := model.boxes[key]
					require.Equal(t, b == nil, epochs == drawn+1, "an epoch for a new mailbox only")
					if b == nil {
						b = &modelBox{epoch: turn.box.epoch}
						model.boxes[key] = b
					}
					b.busy, b.lastPull = true, now
				}
				after := cursor{}
				b := model.boxes[key]
				if b != nil && r.IntN(4) > 0 {
					after = cursor{b.epoch, b.last - min(b.last, uint64(r.IntN(6)))}
					if r.IntN(10) == 0 {
						after.seq = b.last + 1
					}
				} else if r.IntN(2) == 0 {
					after = cursor{epoch2, uint64(r.IntN(9))}
				}
				pass := allPass
				if r.IntN(3) == 0 {
					pass = func(f *forward) bool { return len(f.body)%2 == 0 }
				}
				got, lost := turn.step(after, now, pass)
				kinds[got.kind]++
				switch {
				case model.stopped:
					require.Equal(t, pulled{kind: pullStopped}, got)
				case b == nil || !b.busy || b.epoch != turn.box.epoch:
					require.Equal(t, pulled{kind: pullGone}, got)
				case after.epoch == b.epoch && after.seq > b.last:
					b.lastPull = now
					require.Equal(t, pulled{kind: pullAhead}, got)
				default:
					b.lastPull = now
					skipped := 0
					for len(b.events) > 0 && after.epoch == b.epoch && b.events[0].seq <= after.seq {
						b.events = b.events[1:]
					}
					for len(b.events) > 0 && !pass(b.events[0].fwd) {
						b.events = b.events[1:]
						skipped++
					}
					note(lossList(map[string]int{key: skipped}, whyScope), lost)
					want := pulled{kind: pullEmpty, cursor: cursor{b.epoch, b.last}}
					if len(b.events) > 0 {
						want = pulled{kind: pullEvent, cursor: cursor{b.epoch, b.events[0].seq}, fwd: b.events[0].fwd}
					}
					require.Equal(t, want, got)
				}
				if r.IntN(3) > 0 {
					turn.end()
					if b != nil && b.epoch == turn.box.epoch {
						b.busy = false
					}
					delete(turns, key)
				} else {
					turns[key] = turn
				}
			case op < 93: // the key is gone
				lost := map[string]int{}
				if b := model.boxes[key]; b != nil {
					lost[key] = len(b.events)
					delete(model.boxes, key)
				}
				note(lossList(lost, whyKeyGone), m.forget(key))
			case op < 99:
				now = now.Add(time.Duration(1+r.IntN(24)) * time.Hour)
			case r.IntN(3) == 0: // stop
				lost := map[string]int{}
				for k, b := range model.boxes {
					lost[k] = len(b.events)
				}
				model.boxes, model.stopped = map[string]*modelBox{}, true
				note(lossList(lost, whyStopped), m.stop())
			}
			checkMail(t, m, model)
		}
	}
	for _, k := range []pullKind{pullEvent, pullEmpty, pullAhead, pullGone, pullStopped} {
		assert.Greater(t, kinds[k], 5, "answers of kind %d", k)
	}
	for _, why := range []string{whyFull, whyBytes, whyScope, whyIdle, whyKeyGone, whyStopped} {
		assert.Greater(t, reasons[why], 5, why)
	}
}

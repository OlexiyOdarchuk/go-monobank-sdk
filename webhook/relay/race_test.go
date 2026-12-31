package relay

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeDial answers the connections of a targetDialer.
type fakeDial struct {
	// open counts the connections made and not closed, dialing the calls
	// that have not returned.
	open, dialing atomic.Int32
	// answers has what an address does; one not in it never answers.
	answers map[string]dialAnswer
	started chan string
}

type dialAnswer struct {
	after time.Duration
	err   error
	// deaf is a connection that is made although its context has ended.
	deaf bool
}

type fakeConn struct {
	net.Conn
	addr   string
	closed func()
}

func (c *fakeConn) Close() error {
	c.closed()

	return nil
}

func (f *fakeDial) dial(ctx context.Context, _, address string) (net.Conn, error) {
	f.dialing.Add(1)
	defer f.dialing.Add(-1)
	f.started <- address
	a, ok := f.answers[address]
	if !ok {
		<-ctx.Done()

		return nil, ctx.Err()
	}
	if a.deaf {
		time.Sleep(a.after)
	} else {
		select {
		case <-time.After(a.after):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if a.err != nil {
		return nil, a.err
	}
	f.open.Add(1)

	return &fakeConn{addr: address, closed: func() { f.open.Add(-1) }}, nil
}

// raceOf dials a host with the addresses addrs, and gives how long it took
// and the addresses dialed with their times.
func raceOf(t *testing.T, addrs []string, answers map[string]dialAnswer) (
	conn net.Conn, took time.Duration, dialed map[string]time.Duration, f *fakeDial, err error,
) {
	t.Helper()
	d := newTargetDialer(false)
	lookups := 0
	d.lookup = func(context.Context, string) ([]netip.Addr, error) {
		lookups++
		out := make([]netip.Addr, len(addrs))
		for i, a := range addrs {
			out[i] = netip.MustParseAddr(a)
		}

		return out, nil
	}
	f = &fakeDial{answers: answers, started: make(chan string)}
	d.dial = f.dial
	dialed = make(map[string]time.Duration)
	start := time.Now()
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case a := <-f.started:
				dialed[a] = time.Since(start)
			case <-stop:
				return
			}
		}
	}()
	conn, err = d.DialContext(t.Context(), "tcp", "target.example:443")
	took = time.Since(start)
	assert.Zero(t, f.dialing.Load(), "every connection attempt has ended")
	close(stop)
	<-stopped
	assert.Equal(t, 1, lookups)

	return conn, took, dialed, f, err
}

const (
	silentAddr = "[2606:4700::1]:443"
	secondAddr = "93.184.216.34:443"
	thirdAddr  = "93.184.216.35:443"
)

var threeAddrs = []string{"2606:4700::1", "93.184.216.34", "93.184.216.35"}

func TestDialGoesOnToTheNextAddress(t *testing.T) {
	const ms = time.Millisecond
	down := errors.New("refused")
	for name, tt := range map[string]struct {
		answers map[string]dialAnswer
		winner  string
		took    time.Duration
		dialed  map[string]time.Duration
	}{
		"the first answers": {
			map[string]dialAnswer{silentAddr: {after: 299 * ms}},
			silentAddr, 299 * ms, map[string]time.Duration{silentAddr: 0},
		},
		"the first is silent": {
			map[string]dialAnswer{secondAddr: {after: 20 * ms}},
			secondAddr, 320 * ms, map[string]time.Duration{silentAddr: 0, secondAddr: 300 * ms},
		},
		"two are silent": {
			map[string]dialAnswer{thirdAddr: {after: 20 * ms}},
			thirdAddr, 620 * ms, map[string]time.Duration{silentAddr: 0, secondAddr: 300 * ms, thirdAddr: 600 * ms},
		},
		"the first fails": {
			map[string]dialAnswer{silentAddr: {after: 10 * ms, err: down}, secondAddr: {after: 20 * ms}},
			secondAddr, 30 * ms, map[string]time.Duration{silentAddr: 0, secondAddr: 10 * ms},
		},
		// The pause counts from the start of the address before.
		"the second is silent after a failure": {
			map[string]dialAnswer{silentAddr: {after: 200 * ms, err: down}, thirdAddr: {after: 20 * ms}},
			thirdAddr, 520 * ms, map[string]time.Duration{silentAddr: 0, secondAddr: 200 * ms, thirdAddr: 500 * ms},
		},
		"the first is slow and still wins": {
			map[string]dialAnswer{silentAddr: {after: 400 * ms}, secondAddr: {after: 200 * ms}},
			silentAddr, 400 * ms, map[string]time.Duration{silentAddr: 0, secondAddr: 300 * ms},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn, took, dialed, f, err := raceOf(t, threeAddrs, tt.answers)
				require.NoError(t, err)
				won, ok := conn.(*fakeConn)
				require.True(t, ok)
				assert.Equal(t, tt.winner, won.addr)
				assert.Equal(t, tt.took, took)
				assert.Equal(t, tt.dialed, dialed)
				assert.Equal(t, int32(1), f.open.Load())
			})
		})
	}
}

// A connection that is made after another one won is closed.
func TestDialClosesTheConnectionThatLost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, _, _, f, err := raceOf(t, threeAddrs, map[string]dialAnswer{
			silentAddr: {after: 500 * time.Millisecond, deaf: true}, secondAddr: {after: 100 * time.Millisecond},
		})
		require.NoError(t, err)
		won, ok := conn.(*fakeConn)
		require.True(t, ok)
		assert.Equal(t, secondAddr, won.addr)
		assert.Equal(t, int32(1), f.open.Load(), "only the winner is open")
	})
}

func TestDialFailsWithTheErrorOfTheFirstAddress(t *testing.T) {
	// The first address fails before the others and after them.
	for _, after := range []time.Duration{0, time.Second} {
		synctest.Test(t, func(t *testing.T) {
			first, other := errors.New("first"), errors.New("other")
			conn, took, _, _, err := raceOf(t, threeAddrs, map[string]dialAnswer{
				silentAddr: {after: after, err: first}, secondAddr: {err: other}, thirdAddr: {err: other},
			})
			assert.Nil(t, conn)
			require.ErrorIs(t, err, first)
			assert.Equal(t, after, took)
		})
	}
}

// However many silent addresses a host has, the time of one attempt is the
// limit.
func TestDialEndsWithinOneAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var addrs []string
		for i := range 40 {
			addrs = append(addrs, "93.184.216."+strconv.Itoa(i+1))
		}
		conn, took, dialed, _, err := raceOf(t, addrs, nil)
		assert.Nil(t, conn)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, deliveryTimeout, took)
		assert.Len(t, dialed, 17, "one at 0 and one every 300 ms before 5 s")
	})
}

// One forbidden address among them: none is dialed.
func TestDialChecksEveryAddressBeforeTheFirstConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, _, dialed, _, err := raceOf(t, []string{"93.184.216.34", "93.184.216.35", "10.0.0.1"},
			map[string]dialAnswer{secondAddr: {}})
		require.ErrorIs(t, err, errAddressForbidden)
		assert.Empty(t, dialed)
	})
}

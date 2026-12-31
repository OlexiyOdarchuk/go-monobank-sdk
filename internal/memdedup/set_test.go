package memdedup

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func keys(s *Set) []string {
	var out []string
	for e := s.head; e != nil; e = e.next {
		out = append(out, e.key)
	}

	return out
}

func TestSet_zeroValue(t *testing.T) {
	var s Set
	assert.False(t, s.Has("a"))
	assert.Zero(t, s.Len())
	s.Add("a")
	s.Add("a")
	s.Add("")
	assert.True(t, s.Has("a"))
	assert.False(t, s.Has(""))
	assert.Equal(t, 1, s.Len())
	assert.Equal(t, 100_000, s.capacity)
	assert.Equal(t, 100_000, New(-1).capacity)
}

// The set keeps the last keys used, as a plain list kept in that order does.
func TestSet_keepsTheLastUsed(t *testing.T) {
	const capacity = 5
	s := New(capacity)
	var model []string // most recent first
	use := func(k string) {
		model = append([]string{k}, slices.DeleteFunc(model, func(o string) bool { return o == k })...)
	}
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 5000 {
		k := fmt.Sprint(rnd.IntN(9))
		known := slices.Contains(model, k)
		if rnd.IntN(2) == 0 {
			require.Equal(t, known, s.Has(k))
			if known {
				use(k)
			}
		} else {
			s.Add(k)
			use(k)
			model = model[:min(len(model), capacity)]
		}
		require.Equal(t, model, keys(s))
		require.Equal(t, len(model), s.Len())
	}
}

func TestSet_claims(t *testing.T) {
	s := New(1)
	st, first := s.Claim("a")
	assert.Equal(t, Acquired, st)
	assert.NotEmpty(t, first)
	st, none := s.Claim("a")
	assert.Equal(t, Busy, st)
	assert.Empty(t, none)
	assert.Zero(t, s.Len(), "a claim is not a recorded key")
	assert.False(t, s.Has("a"))

	for _, wrong := range []string{"", "x", first + "0"} {
		require.ErrorIs(t, s.Complete("a", wrong), ErrClaimLost)
		require.ErrorIs(t, s.Release("a", wrong), ErrClaimLost)
	}
	st, _ = s.Claim("a")
	assert.Equal(t, Busy, st, "a wrong token changes nothing")

	require.NoError(t, s.Release("a", first))
	require.ErrorIs(t, s.Release("a", first), ErrClaimLost)
	require.ErrorIs(t, s.Complete("a", ""), ErrClaimLost, "not held at all")
	assert.False(t, s.Has("a"))

	st, second := s.Claim("a")
	assert.Equal(t, Acquired, st)
	assert.NotEqual(t, first, second, "every claim has a token of its own")
	require.ErrorIs(t, s.Complete("a", first), ErrClaimLost, "the claim is somebody else's now")

	// A claim is held whatever is recorded meanwhile.
	s.Add("b")
	s.Add("c")
	st, _ = s.Claim("a")
	assert.Equal(t, Busy, st)
	require.NoError(t, s.Complete("a", second))
	st, none = s.Claim("a")
	assert.Equal(t, Done, st)
	assert.Empty(t, none)
	assert.Equal(t, []string{"a"}, keys(s))
}

func TestSet_oneClaimWins(t *testing.T) {
	s := New(0)
	var wg sync.WaitGroup
	got := make(chan State, 50)
	for range cap(got) {
		wg.Go(func() { st, _ := s.Claim("a"); got <- st })
	}
	wg.Wait()
	close(got)
	acquired := 0
	for st := range got {
		if st == Acquired {
			acquired++
		}
	}
	assert.Equal(t, 1, acquired)
}

// A key forgotten while the bank can still repeat its event is said once per
// window; one forgotten later is not.
func TestSet_forgotTooEarly(t *testing.T) {
	const window = 11 * time.Minute
	now := time.Unix(1000, 0)
	s := New(1)
	s.now = func() time.Time { return now }
	s.Add("0")
	s.Add("1")
	assert.False(t, s.ForgotTooEarly(), "nobody watches")

	s.Watch(window)
	s.Add("2")
	assert.True(t, s.ForgotTooEarly())
	assert.False(t, s.ForgotTooEarly(), "said once")
	now = now.Add(window - 1)
	s.Add("3")
	assert.False(t, s.ForgotTooEarly(), "said less than a window ago")
	now = now.Add(1)
	s.Add("4")
	assert.True(t, s.ForgotTooEarly())

	now = now.Add(window)
	s.Add("5")
	assert.False(t, s.ForgotTooEarly(), "a window without use is long enough")
	now = now.Add(window - 1)
	assert.True(t, s.Has("5")) // a lookup is a use
	now = now.Add(1)
	s.Add("6")
	assert.True(t, s.ForgotTooEarly())
	s.Watch(time.Second)
	now = now.Add(window - 2*time.Second)
	_, token := s.Claim("7")
	require.NoError(t, s.Complete("7", token))
	now = now.Add(2 * time.Second)
	s.Add("8")
	assert.True(t, s.ForgotTooEarly(), "the longest window counts")
}

// BenchmarkSet_memory shows what a full set of the default capacity takes, by
// the length of a key: a personal id, a body's hash, an invoice id with a hash.
// It goes on adding after the set is full, as a server does: the map then
// takes more than when it was filled once.
func BenchmarkSet_memory(b *testing.B) {
	for _, length := range []int{16, 71, 101} {
		b.Run(fmt.Sprint(length), func(b *testing.B) {
			var before, after runtime.MemStats
			for b.Loop() {
				runtime.GC()
				runtime.ReadMemStats(&before)
				s := New(0)
				for i := range 5 * DefaultCapacity {
					s.Add(fmt.Sprintf("%0*d", length, i))
				}
				runtime.GC()
				runtime.ReadMemStats(&after)
				runtime.KeepAlive(s)
			}
			b.ReportMetric(float64(after.HeapAlloc-before.HeapAlloc)/1e6, "MB")
		})
	}
}

func TestRemove(t *testing.T) {
	s := New(2)
	s.Remove("a") // not there
	s.Add("a")
	s.Add("b")
	s.Remove("a")
	assert.False(t, s.Has("a"))
	assert.Equal(t, 1, s.Len())
	s.Add("c")
	assert.True(t, s.Has("b"), "a left a free place")
	s.Remove("b")
	s.Remove("c")
	assert.Zero(t, s.Len())
	(&Set{}).Remove("a")
}

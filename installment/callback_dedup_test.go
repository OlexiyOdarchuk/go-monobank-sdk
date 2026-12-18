package installment

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const cbOrderID = "fa4a8249-336e-4e6d-9b85-79bc8be62377"

// sharedClaims is a ClaimDeduper backed by one map, standing in for a
// store shared by several replicas.
type sharedClaims struct {
	mu         sync.Mutex
	state      map[string]ClaimState // ClaimBusy while held, ClaimDone after Complete
	claimErr   error
	claimAs    ClaimState // when set, Claim answers it
	doneErr    error
	releaseErr error
	claims     int
	releases   int
	ctxErrs    []error // ctx.Err() seen by Complete and Release
	deadlines  []bool  // whether their ctx had a deadline
}

func newSharedClaims() *sharedClaims { return &sharedClaims{state: map[string]ClaimState{}} }

func (s *sharedClaims) Claim(_ context.Context, key string) (ClaimState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claims++
	if s.claimErr != nil {
		return 0, s.claimErr
	}
	if s.claimAs != 0 {
		return s.claimAs, nil
	}
	if st, ok := s.state[key]; ok {
		return st, nil
	}
	s.state[key] = ClaimBusy

	return ClaimAcquired, nil
}

func (s *sharedClaims) seen(ctx context.Context) {
	_, ok := ctx.Deadline()
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	s.deadlines = append(s.deadlines, ok)
}

func (s *sharedClaims) Complete(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen(ctx)
	if s.doneErr != nil {
		return s.doneErr
	}
	s.state[key] = ClaimDone

	return nil
}

func (s *sharedClaims) Release(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen(ctx)
	s.releases++
	if s.releaseErr != nil {
		// As a store that is down: the key stays held.
		return s.releaseErr
	}
	delete(s.state, key)

	return nil
}

// ctxStore is a ContextDeduper whose calls can fail; it records the
// keys it was asked about.
type ctxStore struct {
	mu     sync.Mutex
	keys   map[string]bool
	hasErr error
	addErr error
	asked  []string
}

func newCtxStore() *ctxStore { return &ctxStore{keys: map[string]bool{}} }

func (s *ctxStore) Has(_ context.Context, key string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, key)
	if s.hasErr != nil {
		return false, s.hasErr
	}

	return s.keys[key], nil
}

func (s *ctxStore) Add(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.addErr != nil {
		return s.addErr
	}
	s.keys[key] = true

	return nil
}

// counter is an OnEvent that counts its runs and fails the first
// failFirst of them.
type counter struct {
	n         atomic.Int32
	failFirst int32
}

func (c *counter) onEvent(context.Context, *OrderStateInfo) error {
	if c.n.Add(1) <= c.failFirst {
		return errors.New("OnEvent failed on purpose")
	}

	return nil
}

func post(h http.Handler, c *Client, body string) int {
	return serve(h, cbRequest(context.Background(), body, c.Sign([]byte(body)))).Code
}

// dedupers returns one of each kind of deduper, set in the options.
func dedupers() map[string]func(*CallbackHandlerOptions) {
	return map[string]func(*CallbackHandlerOptions){
		"Dedup":        func(o *CallbackHandlerOptions) { o.Dedup = NewMemoryDeduper(0) },
		"DedupContext": func(o *CallbackHandlerOptions) { o.DedupContext = newCtxStore() },
		"DedupClaim":   func(o *CallbackHandlerOptions) { o.DedupClaim = newSharedClaims() },
	}
}

func TestNewCallbackHandler_dedupConflict(t *testing.T) {
	base := CallbackHandlerOptions{Client: cbClient(t), OnEvent: (&counter{}).onEvent}
	for name, opts := range map[string]CallbackHandlerOptions{
		"Dedup and DedupContext":      {Dedup: NewMemoryDeduper(0), DedupContext: newCtxStore()},
		"Dedup and DedupClaim":        {Dedup: NewMemoryDeduper(0), DedupClaim: newSharedClaims()},
		"DedupContext and DedupClaim": {DedupContext: newCtxStore(), DedupClaim: newSharedClaims()},
	} {
		t.Run(name, func(t *testing.T) {
			opts.Client, opts.OnEvent = base.Client, base.OnEvent
			_, err := NewCallbackHandler(opts)
			require.ErrorIs(t, err, ErrDedupConflict)
		})
	}
}

func TestCallbackHandler_dedupAnswersARepeat200WithoutOnEvent(t *testing.T) {
	for name, set := range dedupers() {
		t.Run(name, func(t *testing.T) {
			var runs counter
			var log errorLog
			opts := CallbackHandlerOptions{Client: cbClient(t), OnEvent: runs.onEvent, OnError: log.add}
			set(&opts)
			h, err := NewCallbackHandler(opts)
			require.NoError(t, err)
			c := cbClient(t)

			assert.Equal(t, http.StatusOK, post(h, c, cbBody))
			assert.Equal(t, http.StatusOK, post(h, c, cbBody), "the repeat")
			assert.Equal(t, int32(1), runs.n.Load(), "the repeat did not run OnEvent")

			// Another state of the same order, and another order, are new.
			assert.Equal(t, http.StatusOK, post(h, c, cbFail))
			assert.Equal(t, http.StatusOK, post(h, c, cbOther))
			assert.Equal(t, int32(3), runs.n.Load())
			assert.Empty(t, log.all())
			assert.Equal(t, 0, h.inflight.Len())
		})
	}
}

// An OnEvent error releases the key, so the callback sent again runs
// OnEvent; once that succeeds, the key is recorded.
func TestCallbackHandler_dedupOnEventErrorReleasesTheKey(t *testing.T) {
	for name, set := range dedupers() {
		t.Run(name, func(t *testing.T) {
			runs := counter{failFirst: 1}
			var log errorLog
			opts := CallbackHandlerOptions{Client: cbClient(t), OnEvent: runs.onEvent, OnError: log.add}
			set(&opts)
			h, err := NewCallbackHandler(opts)
			require.NoError(t, err)
			c := cbClient(t)

			assert.Equal(t, http.StatusInternalServerError, post(h, c, cbBody))
			assert.Equal(t, http.StatusOK, post(h, c, cbBody), "the retry runs OnEvent")
			assert.Equal(t, http.StatusOK, post(h, c, cbBody), "a repeat after the success does not")
			assert.Equal(t, int32(2), runs.n.Load())
			require.Len(t, log.all(), 1)
			if store, ok := opts.DedupClaim.(*sharedClaims); ok {
				assert.Equal(t, 1, store.releases)
			}
		})
	}
}

// A panicking OnEvent releases the key as an error does.
func TestCallbackHandler_dedupPanicReleasesTheKey(t *testing.T) {
	for name, set := range dedupers() {
		t.Run(name, func(t *testing.T) {
			var runs atomic.Int32
			opts := CallbackHandlerOptions{
				Client: cbClient(t),
				OnEvent: func(context.Context, *OrderStateInfo) error {
					if runs.Add(1) == 1 {
						panic("boom")
					}

					return nil
				},
			}
			set(&opts)
			h, err := NewCallbackHandler(opts)
			require.NoError(t, err)
			c := cbClient(t)

			assert.Panics(t, func() { post(h, c, cbBody) })
			assert.Equal(t, 0, h.inflight.Len())
			assert.Equal(t, http.StatusOK, post(h, c, cbBody), "the retry runs OnEvent")
			assert.Equal(t, int32(2), runs.Load())
			if store, ok := opts.DedupClaim.(*sharedClaims); ok {
				assert.Equal(t, 1, store.releases)
			}
		})
	}
}

// Two identical callbacks to one handler at once run OnEvent once: the
// second waits for the first, then finds the key completed.
func TestCallbackHandler_concurrentIdenticalCallbacksRunOnEventOnce(t *testing.T) {
	store := newSharedClaims()
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	waiting := make(chan string, 2)
	var runs atomic.Int32
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t),
		OnEvent: func(context.Context, *OrderStateInfo) error {
			runs.Add(1)
			entered <- struct{}{}
			<-release

			return nil
		},
		DedupClaim: store,
	})
	require.NoError(t, err)
	h.inflight.OnWait = func(key string) { waiting <- key }
	c := cbClient(t)
	postAsync := func() <-chan int {
		done := make(chan int, 1)
		go func() { done <- post(h, c, cbBody) }()

		return done
	}

	first := postAsync()
	recv(t, entered, "the first OnEvent")
	second := postAsync()
	assert.Equal(t, cbOrderID, recv(t, waiting, "the second callback to wait"))
	close(release)

	assert.Equal(t, http.StatusOK, recv(t, first, "the first answer"))
	assert.Equal(t, http.StatusOK, recv(t, second, "the second answer"))
	assert.Equal(t, int32(1), runs.Load())
	assert.Equal(t, 2, store.claims, "the second claimed after the first completed")
	assert.Equal(t, 0, h.inflight.Len())
}

// Many identical callbacks at once, without waiting on each other by
// hand: OnEvent still runs once.
func TestCallbackHandler_manyIdenticalCallbacksRunOnEventOnce(t *testing.T) {
	for name, set := range dedupers() {
		t.Run(name, func(t *testing.T) {
			var runs counter
			opts := CallbackHandlerOptions{Client: cbClient(t), OnEvent: runs.onEvent}
			set(&opts)
			h, err := NewCallbackHandler(opts)
			require.NoError(t, err)
			c := cbClient(t)

			var wg sync.WaitGroup
			codes := make([]int, 16)
			for i := range codes {
				wg.Go(func() { codes[i] = post(h, c, cbBody) })
			}
			wg.Wait()
			for _, code := range codes {
				assert.Equal(t, http.StatusOK, code)
			}
			assert.Equal(t, int32(1), runs.n.Load())
		})
	}
}

// Two replicas sharing a ClaimDeduper: the one that finds the key held
// answers 503 without OnEvent, and after the holder completes, 200
// without OnEvent.
func TestCallbackHandler_dedupClaimAcrossReplicas(t *testing.T) {
	store := newSharedClaims()
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var runs atomic.Int32
	var log errorLog
	newReplica := func() *CallbackHandler {
		h, err := NewCallbackHandler(CallbackHandlerOptions{
			Client: cbClient(t),
			OnEvent: func(context.Context, *OrderStateInfo) error {
				runs.Add(1)
				entered <- struct{}{}
				<-release

				return nil
			},
			DedupClaim: store,
			OnError:    log.add,
		})
		require.NoError(t, err)

		return h
	}
	a, b := newReplica(), newReplica()
	c := cbClient(t)

	first := make(chan int, 1)
	go func() { first <- post(a, c, cbBody) }()
	recv(t, entered, "replica a's OnEvent")

	assert.Equal(t, http.StatusServiceUnavailable, post(b, c, cbBody), "replica b finds the key busy")
	close(release)
	assert.Equal(t, http.StatusOK, recv(t, first, "replica a's answer"))
	assert.Equal(t, http.StatusOK, post(b, c, cbBody), "replica b finds the key done")
	assert.Equal(t, int32(1), runs.Load())

	errs := log.all()
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "processed elsewhere")
}

// A failing deduper is answered as in the SDK's other handlers: a failed
// check is 500 without OnEvent; a failed record is still 200, and this
// handler remembers the key.
func TestCallbackHandler_failingDeduper(t *testing.T) {
	storeErr := errors.New("store is down")

	t.Run("DedupContext Has fails", func(t *testing.T) {
		var runs counter
		var log errorLog
		store := newCtxStore()
		store.hasErr = storeErr
		h, err := NewCallbackHandler(CallbackHandlerOptions{
			Client: cbClient(t), OnEvent: runs.onEvent, DedupContext: store, OnError: log.add,
		})
		require.NoError(t, err)

		assert.Equal(t, http.StatusInternalServerError, post(h, cbClient(t), cbBody))
		assert.Equal(t, int32(0), runs.n.Load())
		errs := log.all()
		require.Len(t, errs, 1)
		assert.ErrorIs(t, errs[0], storeErr)
	})

	t.Run("DedupContext Add fails", func(t *testing.T) {
		var runs counter
		var log errorLog
		store := newCtxStore()
		store.addErr = storeErr
		h, err := NewCallbackHandler(CallbackHandlerOptions{
			Client: cbClient(t), OnEvent: runs.onEvent, DedupContext: store, OnError: log.add,
		})
		require.NoError(t, err)
		c := cbClient(t)

		assert.Equal(t, http.StatusOK, post(h, c, cbBody))
		assert.Equal(t, http.StatusOK, post(h, c, cbBody), "remembered in memory")
		assert.Equal(t, int32(1), runs.n.Load())
		errs := log.all()
		require.Len(t, errs, 1)
		assert.ErrorIs(t, errs[0], storeErr)
	})

	t.Run("DedupClaim", func(t *testing.T) {
		for name, tc := range map[string]struct {
			setup     func(*sharedClaims)
			first     int
			runs      int32
			repeat    int
			releases  int
			failFirst int32 // OnEvent fails its first runs
		}{
			"Claim fails":    {func(s *sharedClaims) { s.claimErr = storeErr }, 500, 0, 500, 0, 0},
			"unknown state":  {func(s *sharedClaims) { s.claimAs = 42 }, 500, 0, 500, 0, 0},
			"Complete fails": {func(s *sharedClaims) { s.doneErr = storeErr }, 200, 1, 200, 0, 0},
			"Release fails":  {func(s *sharedClaims) { s.releaseErr = storeErr }, 500, 1, 200, 1, 1},
			"claim is busy":  {func(s *sharedClaims) { s.claimAs = ClaimBusy }, 503, 0, 503, 0, 0},
			"claim is done":  {func(s *sharedClaims) { s.claimAs = ClaimDone }, 200, 0, 200, 0, 0},
		} {
			t.Run(name, func(t *testing.T) {
				runs := counter{failFirst: tc.failFirst}
				var log errorLog
				store := newSharedClaims()
				tc.setup(store)
				h, err := NewCallbackHandler(CallbackHandlerOptions{
					Client: cbClient(t), OnEvent: runs.onEvent, DedupClaim: store, OnError: log.add,
				})
				require.NoError(t, err)
				c := cbClient(t)

				assert.Equal(t, tc.first, post(h, c, cbBody))
				assert.Equal(t, tc.runs, runs.n.Load())
				assert.Equal(t, tc.releases, store.releases)
				if store.releaseErr != nil {
					// The failed release left the key held in the store.
					assert.Equal(t, ClaimBusy, store.state[DedupKey(&OrderStateInfo{
						OrderID: cbOrderID, State: StateInProcess, OrderSubState: SubWaitingForStoreConfirm,
					})])
					store.state = map[string]ClaimState{}
				}
				assert.Equal(t, tc.repeat, post(h, c, cbBody))
				for _, err := range log.all() {
					assert.NotContains(t, err.Error(), cbOrderID, "no dedup key in errors")
				}
			})
		}
	})
}

// Complete and Release run on a context the request ending does not
// cancel, with their own bound.
func TestCallbackHandler_dedupRecordOutlivesTheRequest(t *testing.T) {
	store := newSharedClaims()
	runs := counter{failFirst: 1}
	h, err := NewCallbackHandler(CallbackHandlerOptions{Client: cbClient(t), OnEvent: runs.onEvent, DedupClaim: store})
	require.NoError(t, err)
	c := cbClient(t)

	for range 2 {
		ctx, cancel := context.WithCancel(context.Background())
		req := cbRequest(ctx, cbBody, c.Sign([]byte(cbBody)))
		h.opts.OnEvent = func(ctx context.Context, info *OrderStateInfo) error {
			cancel()

			return runs.onEvent(ctx, info)
		}
		serve(h, req)
	}
	assert.Equal(t, 1, store.releases)
	assert.Equal(t, []error{nil, nil}, store.ctxErrs, "Release, then Complete, not cancelled with the request")
	assert.Equal(t, []bool{true, true}, store.deadlines)
}

// The deduper sees only callbacks whose signature verified and that
// parsed: nothing from a forged or malformed request reaches it.
func TestCallbackHandler_dedupSeesOnlyVerifiedCallbacks(t *testing.T) {
	var runs counter
	store := newCtxStore()
	h, err := NewCallbackHandler(CallbackHandlerOptions{Client: cbClient(t), OnEvent: runs.onEvent, DedupContext: store})
	require.NoError(t, err)
	c := cbClient(t)

	assert.Equal(t, http.StatusUnauthorized, serve(h, cbRequest(context.Background(), cbBody, "")).Code)
	assert.Equal(t, http.StatusUnauthorized, serve(h, cbRequest(context.Background(), cbFail, cbSignature)).Code)
	assert.Equal(t, http.StatusBadRequest, post(h, c, `{"order_id":"x"}`))
	assert.Empty(t, store.asked)

	assert.Equal(t, http.StatusOK, post(h, c, cbBody))
	assert.Equal(t, []string{cbOrderID + "|IN_PROCESS|WAITING_FOR_STORE_CONFIRM"}, store.asked)
}

// The key is built from the parsed fields, not the body's bytes: the
// same callback with its fields in another order is the same key.
func TestCallbackHandler_dedupKeyIsTheFieldsNotTheBytes(t *testing.T) {
	var runs counter
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t), OnEvent: runs.onEvent, Dedup: NewMemoryDeduper(0),
	})
	require.NoError(t, err)
	c := cbClient(t)
	reordered := `{"state":"IN_PROCESS","order_sub_state":"WAITING_FOR_STORE_CONFIRM","order_id":"` + cbOrderID + `"}`

	assert.Equal(t, http.StatusOK, post(h, c, cbBody))
	assert.Equal(t, http.StatusOK, post(h, c, reordered))
	assert.Equal(t, int32(1), runs.n.Load())
}

func TestDedupKey(t *testing.T) {
	assert.Empty(t, DedupKey(nil))
	assert.Empty(t, DedupKey(&OrderStateInfo{State: StateFail}))
	assert.Equal(t, "o|IN_PROCESS|WAITING_FOR_STORE_CONFIRM",
		DedupKey(&OrderStateInfo{OrderID: "o", State: StateInProcess, OrderSubState: SubWaitingForStoreConfirm}))
	assert.Equal(t, "o|FAIL|", DedupKey(&OrderStateInfo{OrderID: "o", State: StateFail}),
		"a missing order_sub_state is empty, as in monobank-rs")
	assert.Equal(t, DedupKey(&OrderStateInfo{OrderID: "o", State: StateFail, Message: "a"}),
		DedupKey(&OrderStateInfo{OrderID: "o", State: StateFail, Message: "b"}), "message is not in the key")
}

func TestMemoryDeduper(t *testing.T) {
	d := NewMemoryDeduper(2)
	d.Add("")
	assert.False(t, d.Has(""))
	d.Add("a")
	d.Add("b")
	assert.True(t, d.Has("a")) // a is now the most recent
	d.Add("c")                 // evicts b
	assert.True(t, d.Has("a"))
	assert.False(t, d.Has("b"))
	assert.True(t, d.Has("c"))
	d.Add("c")
	assert.Equal(t, 2, d.Len())
}

// No error the handler reports carries the dedup key or the body.
func TestCallbackHandler_dedupErrorsDoNotCarryTheKey(t *testing.T) {
	storeErr := errors.New("store is down")
	var log errorLog
	store := newSharedClaims()
	store.doneErr = storeErr
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t),
		OnEvent: func(_ context.Context, info *OrderStateInfo) error {
			if info.State == StateFail {
				return errors.New("failed")
			}

			return nil
		},
		DedupClaim: store, OnError: log.add,
	})
	require.NoError(t, err)
	c := cbClient(t)
	post(h, c, cbBody)
	post(h, c, cbFail)
	store.claimErr = storeErr
	post(h, c, cbOther)

	errs := log.all()
	require.Len(t, errs, 3)
	for _, e := range errs {
		for _, s := range []string{cbOrderID, "0b1c2d3e", "WAITING_FOR_STORE_CONFIRM", "REJECTED_BY_STORE", "|"} {
			assert.False(t, strings.Contains(e.Error(), s), "%q carries %q", e, s)
		}
	}
}

// A zero-value MemoryDeduper records keys: Add after OnEvent must not
// panic, or the callback would run OnEvent on every resend.
func TestCallbackHandler_zeroMemoryDeduperRecords(t *testing.T) {
	var runs counter
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: cbClient(t), OnEvent: runs.onEvent, Dedup: &MemoryDeduper{},
	})
	require.NoError(t, err)
	c := cbClient(t)

	for range 3 {
		assert.Equal(t, http.StatusOK, post(h, c, cbBody))
	}
	assert.Equal(t, int32(1), runs.n.Load())
}

func TestMemoryDeduper_zeroValue(t *testing.T) {
	var d MemoryDeduper
	assert.Equal(t, 0, d.Len())
	assert.False(t, d.Has("a"))
	for i := range defaultMemoryCapacity + 1 {
		d.Add(string(rune('a')) + strings.Repeat("x", i))
	}
	assert.Equal(t, defaultMemoryCapacity, d.Len(), "the default capacity")
	assert.False(t, d.Has("a"), "the oldest key was evicted")
	assert.True(t, d.Has("a"+strings.Repeat("x", defaultMemoryCapacity)))
}

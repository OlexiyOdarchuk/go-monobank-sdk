package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordFailure is a handler whose deduper cannot record a processed
// event, with an OnError that ends the way a test needs.
type recordFailure struct {
	h       *Handler
	request func() *http.Request
	claims  *sharedClaims // the store of DedupClaim; nil with DedupContext
	runs    atomic.Int32  // of OnEvent or OnUnparsed
	reports atomic.Int32  // of the failed record
	waiting chan struct{} // a delivery waits for another
	entered chan struct{} // OnError runs for the failed record
	release chan struct{} // closed to let that OnError end
}

func newRecordFailure() *recordFailure {
	return &recordFailure{
		waiting: make(chan struct{}, 4),
		entered: make(chan struct{}, 4),
		release: make(chan struct{}),
	}
}

var errRecord = errors.New("store down")

// newRecordFailures returns one handler per way to record a key and per
// kind of event.
// onRecordError is called in OnError with the failed record.
func newRecordFailures(t *testing.T, onRecordError func(f *recordFailure)) map[string]*recordFailure {
	t.Helper()
	runs := map[string]*recordFailure{}
	for name, set := range map[string]func(*Options){
		"DedupContext.Add": func(o *Options) {
			store := newCtxDeduper()
			store.addErr = errRecord
			o.DedupContext = store
		},
		"DedupClaim.Complete": func(o *Options) {
			store := newSharedClaims()
			store.doneErr = errRecord
			o.DedupClaim = store
		},
	} {
		for event, body := range map[string]string{
			"event":    freshBody("acc", "tx", time.Now()),
			"unparsed": `{"type":"StatementItem","data":{"account":"acc","statementItem":{"id":"tx","amount":"1"}}}`,
		} {
			f := newRecordFailure()
			f.request = func() *http.Request { return freshPOST(t, body) }
			opts := Options{
				Keys:       relayKeys(),
				OnEvent:    func(context.Context, *Response) error { f.runs.Add(1); return nil },
				OnUnparsed: func(context.Context, *Unparsed) error { f.runs.Add(1); return nil },
				OnError: func(err error) {
					assert.ErrorIs(t, err, errRecord)
					f.reports.Add(1)
					onRecordError(f)
				},
			}
			set(&opts)
			f.claims, _ = opts.DedupClaim.(*sharedClaims)
			h, err := NewHandler(context.Background(), opts)
			require.NoError(t, err)
			h.inflight.OnWait = func(string) { f.waiting <- struct{}{} }
			f.h = h
			runs[name+", "+event] = f
		}
	}

	return runs
}

// serve delivers the event and recovers a panic the way net/http would,
// reporting it as status -1.
func (f *recordFailure) serve() <-chan int {
	r := f.request()
	done := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		defer func() {
			if recover() != nil {
				done <- -1
			}
		}()
		f.h.ServeHTTP(w, r)
		done <- w.Code
	}()

	return done
}

// The key of an event that was processed but not recorded is remembered
// before OnError runs, so an OnError that panics does not lose it. Its
// claim stays held in the store: other replicas do not get it.
func TestHandler_onErrorPanicKeepsTheKey(t *testing.T) {
	for name, f := range newRecordFailures(t, func(*recordFailure) { panic("OnError failed") }) {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, http.StatusOK, recv(t, f.serve()), "the panic does not change the answer")
			assert.Equal(t, http.StatusOK, recv(t, f.serve()), "the repeat")
			assert.Equal(t, int32(1), f.runs.Load(), "the repeat ran the callback")
			assert.Equal(t, int32(1), f.reports.Load())
			assert.Equal(t, 0, f.h.inflight.Len())
			if f.claims != nil {
				assert.Equal(t, 0, f.claims.releases, "the claim was released")
				assert.Len(t, f.claims.state, 1)
				for _, st := range f.claims.state {
					assert.Equal(t, ClaimBusy, st)
				}
			}
		})
	}
}

// A repeat that arrives while OnError still runs waits for it, then is
// acknowledged without the callback, however OnError ends.
func TestHandler_repeatDuringOnError(t *testing.T) {
	for _, end := range []string{"returns", "panics"} {
		for name, f := range newRecordFailures(t, func(f *recordFailure) {
			f.entered <- struct{}{}
			<-f.release
			if end == "panics" {
				panic("OnError failed")
			}
		}) {
			t.Run(name+", OnError "+end, func(t *testing.T) {
				first := f.serve()
				recv(t, f.entered)
				repeat := f.serve()
				recv(t, f.waiting)
				select {
				case code := <-repeat:
					t.Errorf("the repeat was answered %d before OnError ended", code)
				default:
				}
				close(f.release)

				assert.Equal(t, http.StatusOK, recv(t, first))
				assert.Equal(t, http.StatusOK, recv(t, repeat))
				assert.Equal(t, int32(1), f.runs.Load(), "the repeat ran the callback")
				assert.Equal(t, int32(1), f.reports.Load())
				assert.Equal(t, 0, f.h.inflight.Len())
			})
		}
	}
}

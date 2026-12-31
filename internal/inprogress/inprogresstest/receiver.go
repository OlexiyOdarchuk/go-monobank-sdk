// Package inprogresstest checks how a webhook handler of this module waits:
// a delivery for another one of the same event, and a program for the
// deliveries in progress.
package inprogresstest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// limit is how long a delivery waits for another one of the same event.
const limit = 3 * time.Second

// Handler is a webhook handler of this module.
type Handler interface {
	http.Handler
	WaitForHandlers(ctx context.Context) error
}

// Hooks are what a [Receiver] gives its handler.
type Hooks struct {
	// OnEvent is called by the application's function.
	OnEvent func(ctx context.Context) error
	OnError func(err error)
	// Store is the DedupContext.
	Store *Store
}

// Receiver is a handler to check.
type Receiver struct {
	// Package is the prefix of the errors.
	Package string
	New     func(t *testing.T, hooks Hooks) Handler
	// Signed makes a request with the same signed event each time.
	Signed func(t *testing.T) *http.Request
	// Forged make requests whose signature does not verify.
	Forged map[string]func(t *testing.T) *http.Request
	// SlowKey, when set, makes a handler and a request like Signed that
	// waits 2 s for its key, or for the tokens, when it comes over 30 s after
	// the first one.
	SlowKey func(t *testing.T, hooks Hooks) (Handler, *http.Request)
}

// Store is a context deduper of any of the packages.
type Store struct {
	// Adding, when set, runs at the start of Add.
	Adding func()

	keys sync.Map
}

// Has reports whether key was added.
func (s *Store) Has(_ context.Context, key string) (bool, error) {
	_, ok := s.keys.Load(key)

	return ok, nil
}

// Add records key.
func (s *Store) Add(_ context.Context, key string) error {
	if s.Adding != nil {
		s.Adding()
	}
	s.keys.Store(key, true)

	return nil
}

// Check runs the checks.
func (r Receiver) Check(t *testing.T) {
	t.Run("limit of the wait", r.limit)
	t.Run("limit after a slow body", r.slowBody)
	if r.SlowKey != nil {
		t.Run("limit after a slow key", r.slowKey)
	}
	t.Run("request ends first", r.requestEnds)
	t.Run("wait for the running", r.running)
	t.Run("a new one during the wait", r.newOne)
	t.Run("recording", r.recording)
	t.Run("panic", r.panics)
	t.Run("not signed", r.forged)
	t.Run("HTTP/2", r.http2)
}

// calls is a handler whose OnEvent blocks until release is closed.
type calls struct {
	Handler
	entered, release chan struct{}
	runs             atomic.Int32

	mu   sync.Mutex
	errs []error
}

func (r Receiver) blocking(t *testing.T) *calls {
	return block(func(hooks Hooks) Handler { return r.New(t, hooks) })
}

func block(handler func(Hooks) Handler) *calls {
	c := &calls{entered: make(chan struct{}, 8), release: make(chan struct{})}
	c.Handler = handler(Hooks{
		OnEvent: func(context.Context) error {
			c.runs.Add(1)
			c.entered <- struct{}{}
			<-c.release

			return nil
		},
		OnError: func(err error) {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.errs = append(c.errs, err)
		},
		Store: new(Store),
	})

	return c
}

func (c *calls) errors() []error {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]error(nil), c.errs...)
}

// serve gives h a request on a goroutine of its own. The status comes when it
// is answered, 0 after a panic.
func serve(h http.Handler, req *http.Request) <-chan int {
	status := make(chan int, 1)
	go func() {
		w := httptest.NewRecorder()
		code := 0
		defer func() {
			_ = recover()
			status <- code
		}()
		h.ServeHTTP(w, req)
		code = w.Code
	}()

	return status
}

// answered is the status in ch, or -1 when there is none yet.
func answered(ch <-chan int) int {
	select {
	case status := <-ch:
		return status
	default:
		return -1
	}
}

func want[T comparable](t *testing.T, what string, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func ended() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	return ctx
}

func (r Receiver) wantWaitError(t *testing.T, err, cause error, n string) {
	t.Helper()
	if !errors.Is(err, cause) || !strings.HasPrefix(err.Error(), r.Package+": ") || !strings.Contains(err.Error(), n) {
		t.Errorf("WaitForHandlers: %v, want %s, the package and %q", err, cause, n)
	}
}

func (r Receiver) limit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := r.blocking(t)
		first := serve(c, r.Signed(t))
		<-c.entered
		second := serve(c, r.Signed(t))
		time.Sleep(limit - 1)
		synctest.Wait()
		want(t, "the second before the limit", answered(second), -1)
		time.Sleep(1)
		synctest.Wait()
		want(t, "the second at the limit", answered(second), http.StatusServiceUnavailable)
		errs := c.errors()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "3 s") || errors.Is(errs[0], context.Canceled) {
			t.Errorf("OnError got %v, want one error with the limit", errs)
		}
		want(t, "the first", answered(first), -1)
		close(c.release)
		want(t, "the first", <-first, http.StatusOK)
		want(t, "a repeat", <-serve(c, r.Signed(t)), http.StatusOK)
		want(t, "calls of the function", c.runs.Load(), 1)
	})
}

// The wait for the key and the one for another delivery are one budget.
func (r Receiver) slowKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var slow *http.Request
		c := block(func(hooks Hooks) (h Handler) {
			h, slow = r.SlowKey(t, hooks)

			return h
		})
		c.budget(t, r.Signed(t), slow)
	})
}

func (r Receiver) slowBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := r.Signed(t)
		slow.Body = slowBody{slow.Body}
		r.blocking(t).budget(t, r.Signed(t), slow)
	})
}

type slowBody struct{ io.ReadCloser }

func (b slowBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		time.Sleep(2 * time.Second)
	}

	return n, err
}

// budget checks that slow, which waits 2 s before it can wait for first, is
// answered 3 s after it came.
func (c *calls) budget(t *testing.T, first, slow *http.Request) {
	one := serve(c, first)
	<-c.entered
	time.Sleep(31 * time.Second)
	two := serve(c, slow)
	time.Sleep(limit - 1)
	synctest.Wait()
	want(t, "before the limit", answered(two), -1)
	time.Sleep(1)
	synctest.Wait()
	want(t, "at the limit", answered(two), http.StatusServiceUnavailable)
	if errs := c.errors(); len(errs) != 1 || !strings.Contains(errs[0].Error(), "3 s") {
		t.Errorf("OnError got %v, want one error with the limit", errs)
	}
	close(c.release)
	want(t, "the first", <-one, http.StatusOK)
}

func (r Receiver) requestEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := r.blocking(t)
		first := serve(c, r.Signed(t))
		<-c.entered
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		second := serve(c, r.Signed(t).WithContext(ctx))
		time.Sleep(time.Second)
		synctest.Wait()
		want(t, "the second", answered(second), http.StatusServiceUnavailable)
		if errs := c.errors(); len(errs) != 1 || !errors.Is(errs[0], context.DeadlineExceeded) {
			t.Errorf("OnError got %v, want the context's error", errs)
		}
		close(c.release)
		want(t, "the first", <-first, http.StatusOK)
	})
}

func (r Receiver) running(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := r.blocking(t)
		if err := c.WaitForHandlers(ended()); err != nil {
			t.Errorf("nothing runs: %v", err)
		}
		first := serve(c, r.Signed(t))
		<-c.entered
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		r.wantWaitError(t, c.WaitForHandlers(ctx), context.DeadlineExceeded, "1")
		want(t, "waited", time.Since(start), time.Second)
		second := serve(c, r.Signed(t))
		synctest.Wait()
		r.wantWaitError(t, c.WaitForHandlers(ended()), context.Canceled, "2")

		done := make(chan error, 1)
		go func() { done <- c.WaitForHandlers(context.Background()) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Errorf("WaitForHandlers returned %v while the function ran", err)
			done <- err
		default:
		}
		close(c.release)
		if err := <-done; err != nil {
			t.Errorf("WaitForHandlers: %v", err)
		}
		want(t, "the first", <-first, http.StatusOK)
		want(t, "the second", <-second, http.StatusOK)
	})
}

// A delivery that comes during the wait is processed and waited for.
func (r Receiver) newOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan chan error, 2)
		h := r.New(t, Hooks{
			OnEvent: func(context.Context) error {
				result := make(chan error)
				entered <- result

				return <-result
			},
			OnError: func(error) {}, Store: new(Store),
		})
		first := serve(h, r.Signed(t))
		one := <-entered
		waited := make(chan error, 1)
		go func() { waited <- h.WaitForHandlers(context.Background()) }()
		synctest.Wait()
		second := serve(h, r.Signed(t))
		synctest.Wait()
		one <- errors.New("x")
		two := <-entered
		synctest.Wait()
		want(t, "the first", <-first, http.StatusInternalServerError)
		want(t, "returned before the second", len(waited), 0)
		two <- nil
		want(t, "the second", <-second, http.StatusOK)
		if err := <-waited; err != nil {
			t.Errorf("WaitForHandlers: %v", err)
		}
	})
}

func (r Receiver) recording(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		adding, release := make(chan struct{}), make(chan struct{})
		h := r.New(t, Hooks{
			OnEvent: func(context.Context) error { return nil },
			OnError: func(err error) { t.Error(err) },
			Store:   &Store{Adding: func() { close(adding); <-release }},
		})
		status := serve(h, r.Signed(t))
		<-adding
		r.wantWaitError(t, h.WaitForHandlers(ended()), context.Canceled, "1")
		close(release)
		want(t, "status", <-status, http.StatusOK)
		if err := h.WaitForHandlers(ended()); err != nil {
			t.Errorf("after the record: %v", err)
		}
	})
}

func (r Receiver) panics(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var during error
		var h Handler
		h = r.New(t, Hooks{
			OnEvent: func(context.Context) error {
				during = h.WaitForHandlers(ended())
				panic("x")
			},
			OnError: func(error) {}, Store: new(Store),
		})
		want(t, "status", <-serve(h, r.Signed(t)), 0)
		r.wantWaitError(t, during, context.Canceled, "1")
		if err := h.WaitForHandlers(ended()); err != nil {
			t.Errorf("after the panic: %v", err)
		}
	})
}

// forged looks at the count from OnError, which hears of every refusal.
func (r Receiver) forged(t *testing.T) {
	for name, forged := range r.Forged {
		t.Run(name, func(t *testing.T) {
			var h Handler
			heard := 0
			h = r.New(t, Hooks{
				OnEvent: func(context.Context) error { t.Error("the function ran"); return nil },
				OnError: func(error) {
					heard++
					if err := h.WaitForHandlers(ended()); err != nil {
						t.Errorf("a delivery that is not signed is counted: %v", err)
					}
				},
				Store: new(Store),
			})
			want(t, "status", <-serve(h, forged(t)), http.StatusUnauthorized)
			want(t, "errors", heard, 1)
		})
	}
}

// http2 closes the connection while the function runs: the server's Shutdown
// does not wait for it, WaitForHandlers does.
func (r Receiver) http2(t *testing.T) {
	c := r.blocking(t)
	gone := make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		want(t, "HTTP version", req.ProtoMajor, 2)
		context.AfterFunc(req.Context(), func() { close(gone) })
		c.ServeHTTP(w, req)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	release := sync.OnceFunc(func() { close(c.release) })
	defer release()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	signed := r.Signed(t)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, signed.Body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = signed.Header
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		if resp, err := srv.Client().Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	receive(t, c.entered, "the call of the function")
	cancel()
	receive(t, sent, "the end of the request")
	srv.Client().CloseIdleConnections()
	receive(t, gone, "the server to see the connection closed")

	stop, stopped := context.WithTimeout(t.Context(), 10*time.Second)
	defer stopped()
	if err := srv.Config.Shutdown(stop); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	r.wantWaitError(t, c.WaitForHandlers(ended()), context.Canceled, "1")
	release()
	if err := c.WaitForHandlers(stop); err != nil {
		t.Errorf("WaitForHandlers: %v", err)
	}
	want(t, "calls of the function", c.runs.Load(), 1)
}

func receive(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("no sign of %s", what)
	}
}

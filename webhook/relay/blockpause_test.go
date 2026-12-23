package relay

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// pauseEnv is a relay with the account check, and a bank that can be
// switched to answer with a block page.
type pauseEnv struct {
	t    *testing.T
	bank *fakeBank
	r    *Relay
	errs []error
}

func newPauseEnv(t *testing.T) *pauseEnv {
	e := &pauseEnv{t: t, bank: &fakeBank{}}
	e.r = accountRelay(t, e.bank, &e.errs)

	return e
}

func (e *pauseEnv) whoami(token string) *httptest.ResponseRecorder {
	e.t.Helper()

	return call(e.t, e.r.APIHandler(), http.MethodGet, "/relay/v1/whoami", token, "")
}

// block makes the bank answer every call with a block page and the given
// Retry-After ("" for none).
func (e *pauseEnv) block(retryAfter string) {
	e.bank.retryAfter = retryAfter
	e.bank.page.Store(&bankPage{http.StatusForbidden, "text/html", blockPage})
}

func (e *pauseEnv) unblock() {
	e.bank.retryAfter = ""
	e.bank.page.Store(nil)
}

// unavailable checks token, and that the answer is 503 with retryAfter
// after exactly calls bank calls since the start.
func (e *pauseEnv) unavailable(token, retryAfter string, calls int32) {
	e.t.Helper()
	rec := e.whoami(token)
	require.Equal(e.t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(e.t, "BANK_UNAVAILABLE", errCode(e.t, rec))
	assert.Equal(e.t, retryAfter, rec.Header().Get("Retry-After"))
	assert.Equal(e.t, calls, e.bank.calls.Load(), "bank calls")
}

// After a block page no token is asked about until the pause is over: not
// a new one, and not one accepted lately whose answer is no longer kept.
func TestBlockPageHoldsBackEveryBankCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newPauseEnv(t)
		require.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
		time.Sleep(acceptedFor) // remembered, but its answer is not kept
		e.block("")
		e.unavailable("blocked", "5", 2)
		e.unblock()

		time.Sleep(time.Second)
		e.unavailable("blocked", "4", 2)
		e.unavailable("new", "4", 2)
		e.unavailable(ownerToken, "4", 2)
		assert.Equal(t, http.StatusOK, e.whoami(adminSecret).Code, "other credentials need no bank")
		assert.Equal(t, http.StatusForbidden, e.whoami(wrongKey(1)).Code)

		time.Sleep(3500 * time.Millisecond)
		e.unavailable("new", "1", 2) // 0.5 s left
		time.Sleep(500*time.Millisecond - time.Nanosecond)
		e.unavailable(ownerToken, "1", 2)
		time.Sleep(time.Nanosecond)
		assert.Equal(t, http.StatusForbidden, e.whoami("new").Code, "the pause is over")
		assert.Equal(t, http.StatusOK, e.whoami(ownerToken).Code, "still remembered: it does not wait for the interval")
		assert.Equal(t, int32(4), e.bank.calls.Load())
		assert.Len(t, e.errs, 1, "one report per answer of the bank")
	})
}

// An answer still kept needs no bank call, so it applies during the pause;
// once it is no longer kept, the token waits like any other.
func TestKeptAnswersApplyDuringThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newPauseEnv(t)
		require.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
		time.Sleep(acceptedFor - time.Minute)
		require.Equal(t, http.StatusForbidden, e.whoami(otherToken).Code)
		time.Sleep(bankCheckInterval)
		e.block("300")
		e.unavailable("blocked", "300", 3)
		e.unblock()

		time.Sleep(time.Second)
		assert.Equal(t, http.StatusOK, e.whoami(ownerToken).Code, "accepted 9 minutes ago")
		assert.Equal(t, http.StatusForbidden, e.whoami(otherToken).Code, "refused 6 s ago")
		assert.Len(t, failureTimes(e.r.api, "192.0.2.1"), 2, "a kept refusal counts as before")
		e.unavailable("new", "299", 3)

		time.Sleep(54 * time.Second) // both answers are now too old
		e.unavailable(ownerToken, "245", 3)
		e.unavailable(otherToken, "245", 3)
	})
}

// A kept acceptance without the client-info does not answer GET
// /personal/client-info: that needs the bank.
func TestClientInfoWaitsForThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newPauseEnv(t)
		clientInfo := func() *httptest.ResponseRecorder {
			return call(t, e.r.APIHandler(), http.MethodGet, "/personal/client-info", ownerToken, "")
		}
		require.Equal(t, http.StatusOK, clientInfo().Code)
		time.Sleep(profileFor - time.Second)
		e.block("30")
		e.unavailable("blocked", "30", 2)
		e.unblock()
		assert.Equal(t, http.StatusOK, clientInfo().Code, "the client-info is still kept")
		time.Sleep(2 * time.Second)
		rec := clientInfo()
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "28", rec.Header().Get("Retry-After"))
		assert.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
		assert.Equal(t, int32(2), e.bank.calls.Load())
	})
}

// A token that is held back itself is told the longer of its own wait and
// the pause, whichever that is.
func TestHeldBackTokenIsToldTheLongerWait(t *testing.T) {
	for _, tt := range []struct {
		name, own, pause, want string
		after                  time.Duration
	}{
		{"its own", "60", "", "55", 5 * time.Second},
		{"the pause", "", "300", "300", time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newPauseEnv(t)
				require.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
				time.Sleep(acceptedFor)
				e.bank.down.Store(http.StatusTooManyRequests)
				e.bank.retryAfter = tt.own
				require.Equal(t, http.StatusServiceUnavailable, e.whoami("held").Code)
				time.Sleep(tt.after)
				e.block(tt.pause)
				// Remembered, so it does not wait for the relay's interval.
				require.Equal(t, http.StatusServiceUnavailable, e.whoami(ownerToken).Code)
				e.unavailable("held", tt.want, 3)
			})
		})
	}
}

// The same for the client-info of a token still accepted.
func TestHeldBackClientInfoIsToldTheLongerWait(t *testing.T) {
	for _, tt := range []struct {
		name, own, pause, want string
		after                  time.Duration
	}{
		{"its own", "60", "", "55", 5 * time.Second},
		{"the pause", "", "300", "300", time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newPauseEnv(t)
				clientInfo := func() *httptest.ResponseRecorder {
					return call(t, e.r.APIHandler(), http.MethodGet, "/personal/client-info", ownerToken, "")
				}
				require.Equal(t, http.StatusOK, clientInfo().Code)
				time.Sleep(profileFor + time.Second) // past the timer that drops it
				e.bank.down.Store(http.StatusTooManyRequests)
				e.bank.retryAfter = tt.own
				require.Equal(t, http.StatusServiceUnavailable, clientInfo().Code)
				time.Sleep(tt.after)
				e.block(tt.pause)
				require.Equal(t, http.StatusServiceUnavailable, e.whoami("blocked").Code)
				rec := clientInfo()
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
				assert.Equal(t, tt.want, rec.Header().Get("Retry-After"))
				assert.Equal(t, int32(3), e.bank.calls.Load())
			})
		})
	}
}

func TestBlockPauseLastsAsLongAsTheBankSays(t *testing.T) {
	for _, tt := range []struct {
		name, retryAfter string
		want             time.Duration
	}{
		{"none", "", 5 * time.Second},
		{"30 s", "30", 30 * time.Second},
		{"below the minimum", "2", 5 * time.Second},
		{"5 minutes", "300", 5 * time.Minute},
		{"10 minutes", "600", 5 * time.Minute},
		{"huge", "99999999999999999999", 5 * time.Minute},
		{"zero", "0", 5 * time.Second},
		{"negative", "-30", 5 * time.Second},
		{"garbage", "soon", 5 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newPauseEnv(t)
				e.block(tt.retryAfter)
				e.unavailable("blocked", strconv.Itoa(int(tt.want/time.Second)), 1)
				e.unblock()
				time.Sleep(tt.want - time.Second)
				e.unavailable("new", "1", 1)
				time.Sleep(time.Second)
				assert.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
				assert.Equal(t, int32(2), e.bank.calls.Load())
			})
		})
	}
}

func TestSecondBlockPageRestartsThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newPauseEnv(t)
		e.block("")
		e.unavailable("first", "5", 1)
		time.Sleep(5 * time.Second)
		e.block("20")
		e.unavailable("second", "20", 2)
		e.unblock()
		time.Sleep(19 * time.Second)
		e.unavailable("third", "1", 2)
		time.Sleep(time.Second)
		assert.Equal(t, http.StatusForbidden, e.whoami("third").Code)
	})
}

// blockedAnswer is a block page with the given Retry-After ("" for none).
func blockedAnswer(retryAfter string) *http.Response {
	resp := answer(http.StatusForbidden, blockPage, nil)
	resp.Header.Set("Content-Type", "text/html")
	if retryAfter != "" {
		resp.Header.Set("Retry-After", retryAfter)
	}

	return resp
}

// overlap has two checks at the bank at the same time, both of remembered
// tokens: "fast" gets a block page with fastRetryAfter at once, and "slow"
// gets what slow returns 2 s later. It returns the relay's answer to
// "slow", a function to check more tokens with, all of which the bank
// accepts from then on, and the count of bank calls.
func overlap(t *testing.T, fastRetryAfter string, slow func() (*http.Response, error)) (
	*httptest.ResponseRecorder, func(token string) *httptest.ResponseRecorder, *atomic.Int32,
) {
	t.Helper()
	var blocked atomic.Bool
	var calls atomic.Int32
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		switch {
		case !blocked.Load():
			return answer(http.StatusOK, `{"clientId":"`+ownerID+`"}`, nil), nil
		case req.Header.Get("X-Token") == "slow":
			time.Sleep(2 * time.Second)

			return slow()
		default:
			return blockedAnswer(fastRetryAfter), nil
		}
	})
	r, err := New(Options{AnyAccount: true, API: &APIOptions{
		IngressURL: "https://relay.example/hook",
		AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
			monobank.WithHTTPClient(&http.Client{Transport: rt}),
		}},
	}})
	require.NoError(t, err)
	h := r.APIHandler()
	whoami := func(token string) *httptest.ResponseRecorder {
		return call(t, h, http.MethodGet, "/relay/v1/whoami", token, "")
	}
	for _, token := range []string{"slow", "fast"} {
		require.Equal(t, http.StatusOK, whoami(token).Code)
		time.Sleep(bankCheckInterval)
	}
	time.Sleep(acceptedFor)
	blocked.Store(true)

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- whoami("slow") }()
	synctest.Wait() // its request is at the bank
	require.Equal(t, fastRetryAfter, whoami("fast").Header().Get("Retry-After"))
	rec := <-done
	blocked.Store(false)
	require.Equal(t, int32(4), calls.Load())

	return rec, whoami, &calls
}

// Checks of two remembered tokens can overlap: a block page that arrives
// during the pause does not cut it short.
func TestOverlappingBlockPagesKeepTheLaterEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		_, whoami, calls := overlap(t, "60", func() (*http.Response, error) { return blockedAnswer(""), nil })
		time.Sleep(57500 * time.Millisecond)
		for _, token := range []string{"slow", "fast", "new"} {
			assert.Equal(t, "1", whoami(token).Header().Get("Retry-After"), token)
		}
		assert.Equal(t, int32(4), calls.Load())
		time.Sleep(500 * time.Millisecond)
		assert.Equal(t, http.StatusOK, whoami("slow").Code)
	})
}

// A longer block page that arrives during the pause extends it.
func TestLongerBlockPageExtendsARunningPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec, whoami, calls := overlap(t, "10", func() (*http.Response, error) { return blockedAnswer("100"), nil })
		assert.Equal(t, "100", rec.Header().Get("Retry-After"))
		for _, token := range []string{"fast", "new"} {
			assert.Equal(t, "100", whoami(token).Header().Get("Retry-After"), token)
		}
		time.Sleep(99 * time.Second)
		assert.Equal(t, "1", whoami("new").Header().Get("Retry-After"))
		assert.Equal(t, int32(4), calls.Load())
	})
}

// A check at the bank when another token's block page starts a pause is
// told the time left, 58 s here, whatever kept the bank from answering it,
// unless its own wait is longer.
func TestCheckAtTheBankIsToldTheTimeLeft(t *testing.T) {
	status := func(status int, retryAfter string) func() (*http.Response, error) {
		return func() (*http.Response, error) {
			h := http.Header{}
			if retryAfter != "" {
				h.Set("Retry-After", retryAfter)
			}

			return answer(status, `{}`, h), nil
		}
	}
	for _, tt := range []struct {
		name string
		slow func() (*http.Response, error)
		want string
	}{
		{"block page", func() (*http.Response, error) { return blockedAnswer(""), nil }, "58"},
		{"longer block page", func() (*http.Response, error) { return blockedAnswer("100"), nil }, "100"},
		{"500", status(http.StatusInternalServerError, ""), "58"},
		{"429", status(http.StatusTooManyRequests, "10"), "58"},
		{"longer 429", status(http.StatusTooManyRequests, "100"), "100"},
		{"no clientId", status(http.StatusOK, ""), "58"},
		{"network error", func() (*http.Response, error) { return nil, errors.New("connection refused") }, "58"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rec, whoami, calls := overlap(t, "60", tt.slow)
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
				assert.Equal(t, tt.want, rec.Header().Get("Retry-After"))
				assert.Equal(t, tt.want, whoami("slow").Header().Get("Retry-After"), "the same when asked again")
				assert.Equal(t, int32(4), calls.Load())
			})
		})
	}
}

// The same for a check that was reading the owner's clientId.
func TestFailedOwnerReadIsToldTheTimeLeft(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := ownerRelay(t, &fakeBank{}, &ownerReader{err: errors.New("no answer"), delay: time.Second}, "", nil)
		time.AfterFunc(500*time.Millisecond, func() { r.api.check.pause(time.Minute, time.Now()) })
		rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "60", rec.Header().Get("Retry-After"), "59.5 s left")
	})
}

// Only a block page starts the pause. Any other answer, a refusal too,
// leaves a remembered token free to be asked about at once.
func TestOtherAnswersStartNoPause(t *testing.T) {
	const refusal = `{"errorDescription":"Unknown 'X-Token'"}`
	page := func(status int, contentType, body string) func(*fakeBank) {
		return func(b *fakeBank) { b.page.Store(&bankPage{status, contentType, body}) }
	}
	for _, tt := range []struct {
		name string
		set  func(*fakeBank)
		want int
	}{
		{"JSON 401", page(401, "application/json", refusal), http.StatusForbidden},
		{"JSON 403", page(403, "application/json", refusal), http.StatusForbidden},
		{"403 with no body", page(403, "", ""), http.StatusForbidden},
		{"429", page(429, "application/json", refusal), http.StatusServiceUnavailable},
		{"431", page(431, "text/html", blockPage), http.StatusServiceUnavailable},
		{"500", page(500, "application/json", refusal), http.StatusServiceUnavailable},
		{"HTML 502", page(502, "text/html", blockPage), http.StatusServiceUnavailable},
		{"503", page(503, "text/html", blockPage), http.StatusServiceUnavailable},
		{"network error", func(b *fakeBank) { b.unreached.Store(true) }, http.StatusServiceUnavailable},
		{"200 without clientId", page(200, "application/json", `{}`), http.StatusServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newPauseEnv(t)
				require.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
				time.Sleep(acceptedFor)
				e.bank.retryAfter = "30"
				tt.set(e.bank)
				require.Equal(t, tt.want, e.whoami("new").Code)
				e.unblock()
				e.bank.unreached.Store(false)

				time.Sleep(time.Second)
				assert.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
				assert.Equal(t, int32(3), e.bank.calls.Load())
			})
		})
	}
}

// Checks answered by the pause are not failed credentials, however many
// come, and do not touch the memory of accepted tokens.
func TestBlockPauseCountsNoFailureAndKeepsTheMemory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newPauseEnv(t)
		start := time.Now()
		require.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
		time.Sleep(acceptedFor)
		e.block("300")
		e.unavailable("blocked", "300", 2)
		e.unblock()
		for i := range 3 * failureLimit {
			e.unavailable(fmt.Sprint("new-", i), "300", 2)
			e.unavailable(ownerToken, "300", 2)
		}
		assert.Empty(t, failureTimes(e.r.api, "192.0.2.1"))

		c := e.r.api.check
		c.mu.Lock()
		require.Equal(t, 1, c.known.byAge.Len())
		known, ok := c.known.byAge.Front().Value.(knownToken)
		c.mu.Unlock()
		require.True(t, ok)
		assert.Equal(t, 24*time.Hour, known.until.Sub(start), "neither renewed nor forgotten")
	})
}

func TestConcurrentChecksDuringThePauseDoNotReachTheBank(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newPauseEnv(t)
		require.Equal(t, http.StatusOK, e.whoami(ownerToken).Code)
		time.Sleep(acceptedFor)
		e.block("")
		e.unavailable("blocked", "5", 2)
		e.unblock()
		h := e.r.APIHandler()
		var wg sync.WaitGroup
		for i := range 64 {
			token := ownerToken
			if i%2 == 0 {
				token = fmt.Sprint("new-", i)
			}
			wg.Go(func() {
				time.Sleep(time.Duration(i) * 50 * time.Millisecond)
				req, _ := http.NewRequest(http.MethodGet, "/relay/v1/whoami", nil)
				req.RemoteAddr = fmt.Sprintf("198.51.100.%d:1", i)
				req.Header.Set("X-Token", token)
				rec := newRecorder()
				h.ServeHTTP(rec, req)
				assert.Equal(t, http.StatusServiceUnavailable, rec.status)
			})
		}
		wg.Wait()
		assert.Equal(t, int32(2), e.bank.calls.Load())
	})
}

// A check under way when the pause starts, but not yet at its bank call,
// does not make that call.
func TestCheckUnderWaySeesThePause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBank{}
		r, err := New(Options{Owner: &ownerReader{id: ownerID, delay: time.Second}, API: &APIOptions{
			IngressURL: "https://relay.example/hook",
			AccountCheck: &AccountCheck{Options: []monobank.Option{
				monobank.WithHTTPClient(&http.Client{Transport: fake}),
			}},
		}})
		require.NoError(t, err)
		time.AfterFunc(500*time.Millisecond, func() { r.api.check.pause(5*time.Second, time.Now()) })
		rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "5", rec.Header().Get("Retry-After"), "4.5 s left")
		assert.Zero(t, fake.calls.Load())
	})
}

// The pause holds from before the block is reported, so a slow OnError
// lets no check through.
func TestBlockPauseStartsBeforeTheReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		var h http.Handler
		var during atomic.Int32
		var reported atomic.Bool
		r, err := New(Options{
			AnyAccount: true,
			OnError: func(error) {
				if reported.CompareAndSwap(false, true) {
					during.Store(int32(call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code))
				}
			},
			API: &APIOptions{
				IngressURL: "https://relay.example/hook",
				AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
					monobank.WithHTTPClient(&http.Client{Transport: bank}),
				}},
			},
		})
		require.NoError(t, err)
		h = r.APIHandler()
		require.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		time.Sleep(acceptedFor)
		bank.page.Store(&bankPage{http.StatusForbidden, "text/html", blockPage})
		call(t, h, http.MethodGet, "/relay/v1/whoami", "blocked", "")
		assert.Equal(t, int32(http.StatusServiceUnavailable), during.Load())
		assert.Equal(t, int32(2), bank.calls.Load())
	})
}

// During the pause the owner's clientId is not read either.
func TestBlockPauseHoldsBackTheOwnerRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		owner := &ownerReader{id: ownerID}
		r := ownerRelay(t, &fakeBank{}, owner, "", nil)
		r.api.check.pause(5*time.Second, time.Now())
		h := r.APIHandler()
		require.Equal(t, http.StatusServiceUnavailable, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		assert.Zero(t, owner.calls.Load())
		time.Sleep(5 * time.Second)
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
	})
}

// Nothing of the bank's page, its body or its headers, is passed on.
func TestBlockPauseShowsNothingOfThePage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBank{retryAfter: "page-secret"}
		fake.page.Store(&bankPage{http.StatusForbidden, "text/html; id=page-secret", blockPage})
		var logged bytes.Buffer
		var errs []error
		r, err := New(Options{
			AnyAccount: true,
			OnError:    func(err error) { errs = append(errs, err) },
			API: &APIOptions{
				IngressURL: "https://relay.example/hook",
				AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
					monobank.WithHTTPClient(&http.Client{Transport: fake}),
					monobank.WithLogger(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))),
				}},
			},
		})
		require.NoError(t, err)
		for _, token := range []string{"blocked", "new"} {
			rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", token, "")
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			assert.NotContains(t, rec.Body.String()+fmt.Sprint(rec.Header()), "page-secret")
		}
		require.Len(t, errs, 1)
		assert.NotContains(t, fmt.Sprintf("%v %+v %#v", errs[0], errs[0], errs[0]), "page-secret")
		assert.NotEmpty(t, logged.String())
		assert.NotContains(t, logged.String(), "page-secret")
	})
}

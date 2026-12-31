package relay

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

const (
	ownerToken = "owner-token-uX7q"
	otherToken = "other-account-token-9Kd"
	ownerID    = "owner-client-id"
)

// fakeBank answers GET /personal/client-info in process. It counts calls
// and never keeps the tokens it gets.
type fakeBank struct {
	calls atomic.Int32
	// down, when set, answers every call with this status (0: no error).
	down       atomic.Int32
	retryAfter string
	unreached  atomic.Bool
	// page, when set, is the whole answer to every call.
	page atomic.Pointer[bankPage]
	// hold, when set, runs before every answer; its error ends the call.
	// Set it before the relay is used.
	hold func(ctx context.Context) error
}

// bankPage is an answer with a body and a Content-Type of its own; an
// empty contentType sends no such header.
type bankPage struct {
	status            int
	contentType, body string
}

func (b *fakeBank) RoundTrip(req *http.Request) (*http.Response, error) {
	b.calls.Add(1)
	if b.hold != nil {
		if err := b.hold(req.Context()); err != nil {
			return nil, err
		}
	}
	if b.unreached.Load() {
		return nil, errors.New("connection refused")
	}
	if p := b.page.Load(); p != nil {
		resp := answer(p.status, p.body, nil)
		resp.Header.Del("Content-Type")
		if p.contentType != "" {
			resp.Header.Set("Content-Type", p.contentType)
		}
		if b.retryAfter != "" {
			resp.Header.Set("Retry-After", b.retryAfter)
		}

		return resp, nil
	}
	if req.URL.Path != "/personal/client-info" || req.Method != http.MethodGet {
		return answer(http.StatusNotFound, `{}`, nil), nil
	}
	if s := int(b.down.Load()); s != 0 {
		h := http.Header{}
		if b.retryAfter != "" {
			h.Set("Retry-After", b.retryAfter)
		}

		return answer(s, `{"errorDescription":"try later"}`, h), nil
	}
	switch req.Header.Get("X-Token") {
	case ownerToken:
		return answer(http.StatusOK, `{"clientId":"`+ownerID+`","name":"Owner","webHookUrl":"","accounts":[]}`, nil), nil
	case otherToken:
		return answer(http.StatusOK, `{"clientId":"someone-else","name":"Other"}`, nil), nil
	default:
		return answer(http.StatusForbidden, `{"errorDescription":"Unknown 'X-Token'"}`, nil), nil
	}
}

func answer(status int, body string, h http.Header) *http.Response {
	if h == nil {
		h = http.Header{}
	}
	h.Set("Content-Type", "application/json")

	return &http.Response{
		StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

// accountRelay is a relay with the admin secret and the account-token
// check against bank; errs collects what OnError gets.
func accountRelay(t *testing.T, bank *fakeBank, errs *[]error) *Relay {
	t.Helper()
	var mu sync.Mutex
	r, err := New(Options{
		AnyAccount: true,
		OnError: func(err error) {
			mu.Lock()
			defer mu.Unlock()
			if errs != nil {
				*errs = append(*errs, err)
			}
		},
		API: &APIOptions{
			IngressURL:  "https://relay.example/mono/hook",
			AdminSecret: NewSecret(adminSecret),
			AccountCheck: &AccountCheck{
				ClientID: ownerID,
				Options:  []monobank.Option{monobank.WithHTTPClient(&http.Client{Transport: bank})},
			},
		},
	})
	require.NoError(t, err)

	return r
}

func TestAccountTokenIsCheckedWithTheBank(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		h := accountRelay(t, bank, nil).APIHandler()

		rec := call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.JSONEq(t, `{"kind":"account","id":"account","name":"account","scope":{},"maxTargets":1,"expiresAt":null}`,
			rec.Body.String())
		rec = call(t, h, http.MethodGet, "/relay/v1/keys", ownerToken, "")
		require.Equal(t, http.StatusOK, rec.Code, "the account manages keys")
		assert.Equal(t, int32(1), bank.calls.Load(), "an accepted token is kept for 10 minutes")

		time.Sleep(10 * time.Minute)
		require.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		assert.Equal(t, int32(2), bank.calls.Load(), "after 10 minutes the bank is asked again")

		time.Sleep(bankCheckInterval)
		rec = call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "")
		assert.Equal(t, http.StatusForbidden, rec.Code, "another account's token")
		assert.Equal(t, "FORBIDDEN", errCode(t, rec))
		rec = call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "")
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Equal(t, int32(3), bank.calls.Load(), "a refused token is kept for a minute")

		time.Sleep(time.Minute)
		require.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "").Code)
		assert.Equal(t, int32(4), bank.calls.Load())

		time.Sleep(bankCheckInterval)
		rec = call(t, h, http.MethodGet, "/relay/v1/whoami", "a-token-the-bank-does-not-know", "")
		assert.Equal(t, http.StatusForbidden, rec.Code)
	})
}

// The bank's answer is read as in the clients: without one byte order mark.
func TestAccountCheckSkipsAByteOrderMark(t *testing.T) {
	const info = `{"clientId":"` + ownerID + `","name":"Owner","accounts":[],"other":1}`
	for mark, want := range map[string]int{"": 200, "\ufeff": 200, "\ufeff\ufeff": 503} {
		synctest.Test(t, func(t *testing.T) {
			bank := &fakeBank{}
			bank.page.Store(&bankPage{http.StatusOK, "application/json", mark + info})
			h := accountRelay(t, bank, nil).APIHandler()
			require.Equal(t, want, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code, "%q", mark)
			if want != http.StatusOK {
				return
			}
			rec := call(t, h, http.MethodGet, "/personal/client-info", ownerToken, "")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			assert.InDelta(t, 1, got["other"], 0)
		})
	}
}

func TestBankChecksAreLimitedToOnePerFiveSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		h := accountRelay(t, bank, nil).APIHandler()
		require.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", "random-1", "").Code)
		time.Sleep(2 * time.Second)
		rec := call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))
		assert.Equal(t, "3", rec.Header().Get("Retry-After"))
		assert.Equal(t, int32(1), bank.calls.Load(), "the bank is not asked within 5 s")

		time.Sleep(3 * time.Second)
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		assert.Equal(t, int32(2), bank.calls.Load())
	})
}

func TestBankThatCannotAnswerGives503(t *testing.T) {
	tests := []struct {
		name       string
		set        func(*fakeBank)
		retryAfter string
	}{
		{"5xx", func(b *fakeBank) { b.down.Store(http.StatusBadGateway) }, "5"},
		{"429 with Retry-After", func(b *fakeBank) { b.down.Store(http.StatusTooManyRequests); b.retryAfter = "42" }, "42"},
		{"408", func(b *fakeBank) { b.down.Store(http.StatusRequestTimeout) }, "5"},
		{"network error", func(b *fakeBank) { b.unreached.Store(true) }, "5"},
		{"404 from a wrong base URL", func(b *fakeBank) { b.down.Store(http.StatusNotFound) }, "5"},
		{"400", func(b *fakeBank) { b.down.Store(http.StatusBadRequest) }, "5"},
		{"redirect", func(b *fakeBank) { b.down.Store(http.StatusFound) }, "5"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				bank := &fakeBank{}
				tt.set(bank)
				var errs []error
				r := accountRelay(t, bank, &errs)
				rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "")
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
				assert.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))
				assert.Equal(t, tt.retryAfter, rec.Header().Get("Retry-After"))
				require.Len(t, errs, 1)
				assert.NotContains(t, errs[0].Error(), ownerToken)

				// Not cached and not counted as a failed credential: the
				// same token is accepted once the bank answers.
				bank.down.Store(0)
				bank.unreached.Store(false)
				time.Sleep(time.Minute)
				assert.Equal(t, http.StatusOK, call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
				assert.Empty(t, failureTimes(r.api, "192.0.2.1"))
			})
		})
	}
}

const blockPage = `<!doctype html><html><body>Request blocked. ID: page-secret</body></html>`

// A 403 that is a page and not an answer of the bank's API says nothing
// about the token, neither about a new one nor about one accepted before.
func TestBlockPageIsNotARefusal(t *testing.T) {
	for _, tt := range []struct {
		name       string
		page       bankPage
		retryAfter string
		wait       time.Duration
	}{
		{"HTML", bankPage{http.StatusForbidden, "text/html", blockPage}, "", bankCheckInterval},
		{"HTML with Retry-After", bankPage{http.StatusForbidden, "text/html", blockPage}, "42", 42 * time.Second},
		{"HTML with a charset", bankPage{http.StatusForbidden, "Text/HTML ; charset=page-secret", `{}`}, "", bankCheckInterval},
		{"HTML type, bad parameters", bankPage{http.StatusForbidden, "text/html; page-secret=", ""}, "", bankCheckInterval},
		{"HTML type, no body", bankPage{http.StatusForbidden, "text/html", ""}, "", bankCheckInterval},
		{"HTML type, JSON body", bankPage{http.StatusForbidden, "text/html", `{}`}, "", bankCheckInterval},
		{"a page of no type", bankPage{http.StatusForbidden, "", blockPage}, "", bankCheckInterval},
		{"a page typed as JSON", bankPage{http.StatusForbidden, "application/json", blockPage}, "", bankCheckInterval},
		{"plain text", bankPage{http.StatusForbidden, "text/plain", "page-secret"}, "", bankCheckInterval},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var errs []error
				bank := &fakeBank{retryAfter: tt.retryAfter}
				r := accountRelay(t, bank, &errs)
				h := r.APIHandler()
				whoami := func(token string) *httptest.ResponseRecorder {
					return call(t, h, http.MethodGet, "/relay/v1/whoami", token, "")
				}
				unavailable := func(rec *httptest.ResponseRecorder) {
					t.Helper()
					require.Equal(t, http.StatusServiceUnavailable, rec.Code)
					assert.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))
					assert.Equal(t, strconv.Itoa(int(tt.wait.Seconds())), rec.Header().Get("Retry-After"))
				}

				bank.page.Store(&tt.page)
				unavailable(whoami(ownerToken))
				unavailable(whoami("another-token"))
				assert.Equal(t, int32(1), bank.calls.Load(), "no other token is asked about either")
				unavailable(whoami(ownerToken))
				assert.Equal(t, int32(1), bank.calls.Load(), "the bank is not asked again before the wait is over")
				require.Len(t, errs, 1, "reported once")
				assert.Contains(t, errs[0].Error(), "HTTP 403")
				assert.NotContains(t, errs[0].Error(), "page-secret")
				assert.NotContains(t, errs[0].Error(), ownerToken)
				bank.page.Store(nil)
				time.Sleep(tt.wait)
				require.Equal(t, http.StatusOK, whoami(ownerToken).Code, "not kept as a refusal")

				time.Sleep(acceptedFor)
				bank.page.Store(&tt.page)
				calls := bank.calls.Load()
				unavailable(whoami(ownerToken))
				// The check of a remembered token does not use the relay's
				// interval, so only the pause can hold back this one.
				unavailable(whoami("another-token"))
				assert.Equal(t, calls+1, bank.calls.Load(), "every form of the page holds back every token")
				bank.page.Store(nil)
				time.Sleep(tt.wait)
				require.Equal(t, http.StatusForbidden, whoami("unknown").Code, "uses the relay's interval")
				assert.Equal(t, http.StatusOK, whoami(ownerToken).Code, "still remembered: it does not wait")
				assert.Len(t, failureTimes(r.api, "192.0.2.1"), 1, "only the unknown token is counted")
			})
		})
	}
}

// An answer of the bank's API refuses the token, and so do a 403 that
// carries nothing to tell it from one, and any 401.
func TestRefusalsOfTheBank(t *testing.T) {
	const refusal = `{"errorDescription":"Unknown 'X-Token'"}`
	for _, tt := range []struct {
		name string
		page bankPage
	}{
		{"JSON 403", bankPage{http.StatusForbidden, "application/json", refusal}},
		{"JSON 403 of no type", bankPage{http.StatusForbidden, "", refusal}},
		{"JSON 403 of an unknown type", bankPage{http.StatusForbidden, "application/x-unknown", refusal}},
		{"403 with no body", bankPage{http.StatusForbidden, "", ""}},
		{"403 with a blank body", bankPage{http.StatusForbidden, "text/plain", "\r\n"}},
		{"JSON 403 behind a mark", bankPage{http.StatusForbidden, "application/json", "\ufeff" + refusal}},
		{"JSON 401", bankPage{http.StatusUnauthorized, "application/json", refusal}},
		{"HTML 401", bankPage{http.StatusUnauthorized, "text/html", blockPage}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var errs []error
				bank := &fakeBank{}
				bank.page.Store(&tt.page)
				r := accountRelay(t, bank, &errs)
				rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "")
				assert.Equal(t, http.StatusForbidden, rec.Code)
				assert.Equal(t, "FORBIDDEN", errCode(t, rec))
				assert.Len(t, failureTimes(r.api, "192.0.2.1"), 1)
				assert.Empty(t, errs)
			})
		})
	}
}

// bodyFunc is a response body whose first Read calls the function.
type bodyFunc func() io.Reader

func (f bodyFunc) Read(p []byte) (int, error) { return f().Read(p) }

// Checks of different tokens run at the same time, and each reads the
// Content-Type of its own answer: a page that comes for one while the body
// of another is still being read does not change what the other says.
func TestConcurrentChecksReadTheirOwnAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const refused, blocked = "token-refused", "token-blocked"
		var refuse atomic.Bool
		reading, release := make(chan struct{}), make(chan struct{})
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if !refuse.Load() {
				return answer(http.StatusOK, `{"clientId":"`+ownerID+`"}`, nil), nil
			}
			if req.Header.Get("X-Token") == blocked {
				resp := answer(http.StatusForbidden, blockPage, nil)
				resp.Header.Set("Content-Type", "text/html")

				return resp, nil
			}
			body := strings.NewReader(`{"errorDescription":"Unknown 'X-Token'"}`)
			wait := sync.OnceFunc(func() { close(reading); <-release })
			resp := answer(http.StatusForbidden, "", nil)
			resp.ContentLength = -1
			resp.Body = io.NopCloser(bodyFunc(func() io.Reader { wait(); return body }))

			return resp, nil
		})
		r, err := New(Options{AnyAccount: true, API: &APIOptions{
			IngressURL: "https://relay.example/hook",
			AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
				monobank.WithHTTPClient(&http.Client{Transport: rt}),
			}},
		}})
		require.NoError(t, err)
		h := r.APIHandler()
		whoami := func(token string) int {
			req, _ := http.NewRequest(http.MethodGet, "/relay/v1/whoami", nil)
			req.RemoteAddr = "192.0.2.1:1"
			req.Header.Set("X-Token", token)
			rec := newRecorder()
			h.ServeHTTP(rec, req)

			return rec.status
		}
		// Tokens accepted before do not wait for the relay's interval, so
		// their next checks can overlap.
		for _, token := range []string{refused, blocked} {
			require.Equal(t, http.StatusOK, whoami(token))
			time.Sleep(bankCheckInterval)
		}
		time.Sleep(acceptedFor)
		refuse.Store(true)

		status := make(chan int, 1)
		go func() { status <- whoami(refused) }()
		<-reading
		assert.Equal(t, http.StatusServiceUnavailable, whoami(blocked))
		close(release)
		assert.Equal(t, http.StatusForbidden, <-status, "a JSON 403 is a refusal")
	})
}

// The application's response hook still runs, once per call.
func TestAccountCheckKeepsTheResponseHook(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		var hooked atomic.Int32
		r, err := New(Options{AnyAccount: true, API: &APIOptions{
			IngressURL: "https://relay.example/hook",
			AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
				monobank.WithHTTPClient(&http.Client{Transport: bank}),
				monobank.WithResponseHook(func(*http.Response, error) { hooked.Add(1) }),
			}},
		}})
		require.NoError(t, err)
		for i, token := range []string{ownerToken, otherToken} {
			call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", token, "")
			assert.Equal(t, int32(i+1), hooked.Load())
			time.Sleep(bankCheckInterval)
		}
	})
}

// blockingLimiter is an application's limiter with no request left: it
// counts who asks, and lets nobody through.
type blockingLimiter struct{ waits atomic.Int32 }

func (l *blockingLimiter) Wait(ctx context.Context) error {
	l.waits.Add(1)
	<-ctx.Done()

	return ctx.Err()
}

// The check neither waits for the application's limiter nor spends its
// requests; the relay's own interval and the other options still hold.
func TestAccountCheckDoesNotUseTheApplicationsLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		limiter := &blockingLimiter{}
		var hosts []string
		r, err := New(Options{AnyAccount: true, API: &APIOptions{
			IngressURL: "https://relay.example/hook",
			AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
				monobank.WithRateLimiter(limiter),
				monobank.WithBaseURL("https://bank.example"),
				monobank.WithHTTPClient(&http.Client{Transport: bank}),
				monobank.WithRequestHook(func(req *http.Request) { hosts = append(hosts, req.URL.Host) }),
			}},
		}})
		require.NoError(t, err)
		h := r.APIHandler()

		start := time.Now()
		require.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		assert.Zero(t, time.Since(start), "the check is not delayed")

		rec := call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "5", rec.Header().Get("Retry-After"), "the relay's own interval")
		assert.Equal(t, int32(1), bank.calls.Load())
		time.Sleep(bankCheckInterval)
		assert.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "").Code)

		assert.Zero(t, limiter.waits.Load(), "the application's limiter is not asked")
		assert.Equal(t, []string{"bank.example", "bank.example"}, hosts)
	})
}

func TestAccountCheckDoesNotRetryBankErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int32
		retryAfter string
	}{
		{name: "5xx", status: http.StatusInternalServerError},
		{name: "429 with Retry-After", status: http.StatusTooManyRequests, retryAfter: "1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				bank := &fakeBank{retryAfter: tt.retryAfter}
				bank.down.Store(tt.status)
				r, err := New(Options{AnyAccount: true, API: &APIOptions{
					IngressURL: "https://relay.example/hook",
					AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
						monobank.WithHTTPClient(&http.Client{Transport: bank}),
						// The cap is above the 1 s Retry-After: below it the client
						// would not retry the 429 at all and the case would prove nothing.
						monobank.WithRetry(3, time.Millisecond, 2*time.Second),
					}},
				}})
				require.NoError(t, err)

				rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "")
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
				assert.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))
				assert.Equal(t, int32(1), bank.calls.Load(), "the bank check is sent once despite retry options")
			})
		})
	}
}

func TestClientInfoWithoutClientIDGives503(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		rt := roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)

			return answer(http.StatusOK, `{"name":"x"}`, nil), nil
		})
		r, err := New(Options{AnyAccount: true, API: &APIOptions{
			IngressURL: "https://relay.example/hook",
			AccountCheck: &AccountCheck{ClientID: ownerID, Options: []monobank.Option{
				monobank.WithHTTPClient(&http.Client{Transport: rt}),
				monobank.WithRetry(3, time.Millisecond, time.Millisecond),
			}},
		}})
		require.NoError(t, err)
		rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, int32(1), calls.Load(), "the check is sent once, whatever the options say")
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAccountTokenIsRefusedWithoutTheCheck(t *testing.T) {
	r := adminRelay(t)
	rec := call(t, r.APIHandler(), http.MethodGet, "/relay/v1/whoami", ownerToken, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

// failureTimes returns the failures counted for a client key.
func failureTimes(a *api, client string) []time.Time {
	a.failures.mu.Lock()
	defer a.failures.mu.Unlock()
	if f := a.failures.clients[client]; f != nil {
		return append([]time.Time(nil), f.times...)
	}

	return nil
}

// wrongKey is in the relay-key form and is no key of the relay.
func wrongKey(i int) string {
	return fmt.Sprintf("mrk_zzzzzzzzzz_%043d", i)
}

func TestFailedCredentialsAreLimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		r := accountRelay(t, bank, nil)
		h := r.APIHandler()
		const limited, other = "198.51.100.7:4000", "203.0.113.5:4000"

		for range 3 {
			require.Equal(t, http.StatusUnauthorized, call(t, h, http.MethodGet, "/relay/v1/whoami", "", "", limited).Code,
				"a missing token is not a failed credential")
		}
		for i := range failureLimit {
			rec := call(t, h, http.MethodGet, "/relay/v1/whoami", wrongKey(i), "", limited)
			require.Equal(t, http.StatusForbidden, rec.Code, "attempt %d", i)
		}
		rec := call(t, h, http.MethodGet, "/relay/v1/whoami", wrongKey(99), "", limited)
		assert.Equal(t, http.StatusTooManyRequests, rec.Code)
		assert.Equal(t, "RATE_LIMITED", errCode(t, rec))
		assert.Equal(t, "60", rec.Header().Get("Retry-After"))

		// Over the limit, nothing is checked: not the admin secret, not the
		// account token, and the bank is not called.
		assert.Equal(t, http.StatusTooManyRequests, call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", limited).Code)
		assert.Equal(t, http.StatusTooManyRequests, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "", limited).Code)
		assert.Zero(t, bank.calls.Load())
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", other).Code,
			"another address has its own counter")

		time.Sleep(30 * time.Second)
		rec = call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", limited)
		assert.Equal(t, "30", rec.Header().Get("Retry-After"))
		time.Sleep(30 * time.Second)
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", limited).Code,
			"a minute after the failures the address may try again")
	})
}

func TestFailureLimitCountsIPv6By64AndUnknownAddressesTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := adminRelay(t).APIHandler()
		for i := range failureLimit {
			call(t, h, http.MethodGet, "/relay/v1/whoami", wrongKey(i), "", fmt.Sprintf("[2001:db8:1:2::%x]:443", i+1))
		}
		assert.Equal(t, http.StatusTooManyRequests,
			call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", "[2001:db8:1:2:ffff::1]:443").Code)
		assert.Equal(t, http.StatusOK,
			call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", "[2001:db8:1:3::1]:443").Code)

		for i := range failureLimit {
			call(t, h, http.MethodGet, "/relay/v1/whoami", wrongKey(i), "", "pipe")
		}
		assert.Equal(t, http.StatusTooManyRequests,
			call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", "").Code,
			"requests without a known address share one counter")
	})
}

func TestParallelAttemptsCannotPassTheLimit(t *testing.T) {
	h := adminRelay(t).APIHandler()
	var forbidden, limited atomic.Int32
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() {
			req, _ := http.NewRequest(http.MethodGet, "/relay/v1/whoami", nil)
			req.RemoteAddr = "198.51.100.7:1"
			req.Header.Set("X-Token", wrongKey(i))
			rec := newRecorder()
			h.ServeHTTP(rec, req)
			switch rec.status {
			case http.StatusForbidden:
				forbidden.Add(1)
			case http.StatusTooManyRequests:
				limited.Add(1)
			}
		})
	}
	wg.Wait()
	assert.LessOrEqual(t, forbidden.Load(), int32(failureLimit))
	assert.Equal(t, int32(64), forbidden.Load()+limited.Load())
}

// recorder is a minimal ResponseWriter safe to use from a goroutine of
// its own.
type recorder struct {
	header http.Header
	status int
}

func newRecorder() *recorder { return &recorder{header: http.Header{}} }

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) Write(b []byte) (int, error) { return len(b), nil }
func (r *recorder) WriteHeader(status int)      { r.status = status }

func TestFullFailureLimiterForgetsTheOldestFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l failureLimiter
		fail := func(client string) {
			t.Helper()
			slot, _, ok := l.begin(client, time.Now())
			require.True(t, ok)
			require.Equal(t, client, slot, "every client has a counter of its own")
			l.end(slot, true, time.Now())
		}
		fail("first")
		time.Sleep(time.Second)
		for i := range maxFailureClients - 1 {
			fail(fmt.Sprint(i))
		}
		require.Len(t, l.clients, maxFailureClients)
		// "first" is made to fail again, so its last failure is the newest;
		// "0" now has the oldest one.
		time.Sleep(time.Second)
		fail("first")
		fail("new")
		assert.Len(t, l.clients, maxFailureClients)
		assert.Contains(t, l.clients, "first")
		assert.Contains(t, l.clients, "new")
		assert.NotContains(t, l.clients, "0", "the client whose last failure is oldest made room")
	})
}

func TestSucceedingClientsTakeNoRoomInTheLimiter(t *testing.T) {
	var l failureLimiter
	now := time.Now()
	for i := range 3 * maxFailureClients {
		slot, _, ok := l.begin(fmt.Sprint(i), now)
		require.True(t, ok)
		l.end(slot, false, now)
	}
	assert.Empty(t, l.clients)
	assert.Zero(t, l.byLastFailure.Len())

	slot, _, _ := l.begin("failing", now)
	l.end(slot, true, now)
	later := now.Add(failureWindow)
	slot, _, _ = l.begin("failing", later)
	l.end(slot, false, later)
	assert.Empty(t, l.clients, "a client whose failures expired is dropped")
}

func TestUnknownHopsAreCountedPerProxy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newAPIRelay(t, APIOptions{
			AdminSecret:    NewSecret(adminSecret),
			TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
		})
		h := r.APIHandler()
		viaProxy := func(token, xff string) int {
			req, _ := http.NewRequest(http.MethodGet, "/relay/v1/whoami", nil)
			req.RemoteAddr = "10.0.0.1:5000"
			req.Header.Set("X-Forwarded-For", xff)
			req.Header.Set("X-Token", token)
			rec := newRecorder()
			h.ServeHTTP(rec, req)

			return rec.status
		}
		for i := range failureLimit {
			require.Equal(t, http.StatusForbidden, viaProxy(wrongKey(i), "unknown"))
		}
		assert.Equal(t, http.StatusTooManyRequests, viaProxy(adminSecret, "unknown"))
		assert.Equal(t, http.StatusOK, viaProxy(adminSecret, "203.0.113.9:4444"), "a hop with a port is its address")
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", adminSecret, "", "pipe").Code,
			"unknown hops do not share the counter of peers without an address")
		assert.Equal(t, "unknown@10.0.0.1", r.api.clientKey(func() *http.Request {
			req, _ := http.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = "10.0.0.1:5000"
			req.Header.Set("X-Forwarded-For", "unknown")

			return req
		}()))
	})
}

func TestClientAddress(t *testing.T) {
	a := &api{trustedProxies: []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("fd00::/8"),
	}}
	tests := []struct {
		name, remote string
		xff          []string
		want         string // "" for unknown
	}{
		{"direct peer", "203.0.113.9:5000", nil, "203.0.113.9"},
		{"untrusted peer: X-Forwarded-For ignored", "203.0.113.9:5000", []string{"1.1.1.1"}, "203.0.113.9"},
		{"IPv4-mapped peer", "[::ffff:203.0.113.9]:5000", nil, "203.0.113.9"},
		{"bare address", "203.0.113.9", nil, "203.0.113.9"},
		{"no address", "", nil, ""},
		{"trusted proxy", "10.0.0.1:5000", []string{"203.0.113.9"}, "203.0.113.9"},
		{"right-most untrusted", "10.0.0.1:5000", []string{"1.1.1.1, 203.0.113.9, 10.0.0.2"}, "203.0.113.9"},
		{"several headers", "10.0.0.1:5000", []string{"1.1.1.1", "203.0.113.9"}, "203.0.113.9"},
		{"all trusted", "10.0.0.1:5000", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"},
		{"trusted proxy without header", "10.0.0.1:5000", nil, "10.0.0.1"},
		{"hop with a port", "10.0.0.1:5000", []string{"203.0.113.9:80"}, "203.0.113.9"},
		{"IPv6 hop with a port", "10.0.0.1:5000", []string{"[2001:db8::7]:443"}, "2001:db8::7"},
		{"unknown hop", "10.0.0.1:5000", []string{"unknown"}, ""},
		{"IPv6 behind an IPv6 proxy", "[fd00::1]:5000", []string{"2001:db8::7"}, "2001:db8::7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			addr, _, ok := a.clientAddr(req)
			if tt.want == "" {
				assert.False(t, ok)

				return
			}
			require.True(t, ok)
			assert.Equal(t, tt.want, addr.String())
		})
	}
}

func TestClientAddressWithIPv4MappedTrustedProxy(t *testing.T) {
	r, err := New(Options{AnyAccount: true, API: &APIOptions{
		IngressURL:     "https://relay.example/hook",
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("::ffff:10.0.0.0/104")},
	}})
	require.NoError(t, err)

	req, err := http.NewRequest(http.MethodGet, "/", nil)
	require.NoError(t, err)
	req.RemoteAddr = "10.0.0.5:5000"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")

	addr, _, ok := r.api.clientAddr(req)
	require.True(t, ok)
	assert.Equal(t, "203.0.113.9", addr.String())
}

func TestNewNormalizesIPv4MappedTrustedProxies(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"mapped /96", "::ffff:0:0/96", "0.0.0.0/0"},
		{"mapped /104", "::ffff:10.0.0.0/104", "10.0.0.0/8"},
		{"mapped with host bits", "::ffff:10.1.2.3/104", "10.0.0.0/8"},
		{"mapped /128", "::ffff:10.1.2.3/128", "10.1.2.3/32"},
		{"unmapped IPv6", "2001:db8::/32", "2001:db8::/32"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := netip.MustParsePrefix(tt.in)
			r, err := New(Options{AnyAccount: true, API: &APIOptions{
				IngressURL: "https://relay.example/hook", TrustedProxies: []netip.Prefix{p},
			}})
			require.NoError(t, err)
			require.Len(t, r.api.trustedProxies, 1)
			assert.Equal(t, tt.want, r.api.trustedProxies[0].String())
		})
	}
}

// ::ffff:0:0/96 holds the IPv4 addresses in their mapped form. An IPv6
// network over all of it looks as if it had every IPv4 proxy, and has none.
func TestNewRefusesProxiesOverTheMappedRange(t *testing.T) {
	for in, refused := range map[string]bool{
		"::/0": true, "::/1": true, "::/79": true, "::/80": true, "2001:db8::/0": true, "::fffe:0:0/95": true, "::1/64": true,
		"::/81": false, "::/96": false, "::1/128": false, "8000::/1": false, "::fffe:0:0/96": false,
		"fd00::/8": false, "::ffff:0:0/96": false, "0.0.0.0/0": false,
	} {
		_, err := New(Options{AnyAccount: true, API: &APIOptions{
			IngressURL:     "https://relay.example/hook",
			TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32"), netip.MustParsePrefix(in)},
		}})
		if !refused {
			require.NoError(t, err, in)

			continue
		}
		require.ErrorIs(t, err, ErrInvalidAPIOptions, in)
		assert.Contains(t, err.Error(), "TrustedProxies[1]")
		assert.Contains(t, err.Error(), "::1/128", "how to write one address")
	}
}

// RFC 9110, 5.5: whitespace around a field value is not part of it, and a
// line break cannot be in one.
func TestNewRefusesAdminSecretThatNoHeaderCarries(t *testing.T) {
	for _, secret := range []string{
		adminSecret + " ", " " + adminSecret, adminSecret + "\t", "\t" + adminSecret, adminSecret + "\n", adminSecret + "\r\n", adminSecret + "\r",
		adminSecret + "\x00", adminSecret + "\x7f" + adminSecret, adminSecret + "\x1f" + adminSecret, adminSecret + "\n" + adminSecret,
		strings.Repeat(" ", 32),
		// What a client of the SDK refuses as its token (package auth).
		"адмін-секрет із літерами поза ASCII 012345", "\u00a0" + adminSecret + "\u00a0",
	} {
		_, err := New(Options{AnyAccount: true, API: &APIOptions{
			IngressURL: "https://relay.example/hook", AdminSecret: NewSecret(secret),
		}})
		require.ErrorIs(t, err, ErrInvalidAPIOptions, "%q", secret)
		assert.Contains(t, err.Error(), "AdminSecret")
		assert.NotContains(t, err.Error(), adminSecret)
	}
	// These reach the relay as they are, also through net/http.
	for _, inside := range []string{
		"admin secret with spaces inside 0123456789", "admin\tsecret with a tab inside 0123456789",
	} {
		srv := httptest.NewServer(newAPIRelay(t, APIOptions{AdminSecret: NewSecret(inside)}).APIHandler())
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/relay/v1/whoami", http.NoBody)
		require.NoError(t, err)
		req.Header.Set("X-Token", inside)
		resp, err := srv.Client().Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		srv.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode, "%q", inside)
	}
}

// A client-info with an errCode, an errorCode, an errorDescription or a top-level member twice, or that is not UTF-8, counts
// as no answer: 503, and no failed credential.
func TestUnclearClientInfoIs503(t *testing.T) {
	const id = `"clientId":"` + ownerID + `"`
	for _, tt := range []struct {
		name, body string
		ok         bool
	}{
		{"plain", `{` + id + `,"name":"Owner"}`, true},
		{"a repeat below the top level", `{` + id + `,"accounts":[{"id":"a","id":"b"}],"x":{"y":1,"y":2}}`, true},
		{"names that differ in letter case", `{` + id + `,"name":"a","Name":"b"}`, true},
		{"a member twice", `{` + id + `,"name":"family","name":"family"}`, false},
		{"a member twice, one escaped", `{` + id + `,"name":"family","n\u0061me":"other"}`, false},
		{"an errCode", `{` + id + `,"errCode":"family"}`, false},
		{"an errorCode", `{` + id + `,"errorCode":"family"}`, false},
		{"an errorDescription", `{` + id + `,"errorDescription":"family"}`, false},
		{"clientId twice", `{` + id + `,` + id + `}`, false},
		{"another account's with a member twice", `{"clientId":"someone-else","name":"family","name":"b"}`, false},
		{"a string that is not UTF-8", `{` + id + ",\"name\":\"family\xff\"}", false},
		{"not UTF-8 below the top level", `{` + id + ",\"jars\":[{\"title\":\"family\xc3\"}]}", false},
	} {
		for _, path := range []string{"/relay/v1/whoami", pathClientInfo} {
			t.Run(tt.name+" "+path, func(t *testing.T) {
				var errs []error
				bank := &fakeBank{}
				bank.page.Store(&bankPage{status: http.StatusOK, contentType: "application/json", body: tt.body})
				r := accountRelay(t, bank, &errs)
				rec := call(t, r.APIHandler(), http.MethodGet, path, ownerToken, "")
				if tt.ok {
					assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
					assert.Empty(t, errs)

					return
				}
				assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
				assert.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))
				assert.Equal(t, "5", rec.Header().Get("Retry-After"))
				assert.Empty(t, r.api.failures.clients, "not a failed credential")
				require.Len(t, errs, 1)
				assert.NotContains(t, errs[0].Error(), "family")
			})
		}
	}
}

func TestNewChecksAPIOptions(t *testing.T) {
	tests := []struct {
		name string
		api  APIOptions
	}{
		{"no ingress", APIOptions{}},
		{"ingress not a URL", APIOptions{IngressURL: "relay.example/hook"}},
		{"short admin secret", APIOptions{IngressURL: "https://r.example/h", AdminSecret: NewSecret("short-secret")}},
		{"admin secret not ASCII", APIOptions{IngressURL: "https://r.example/h", AdminSecret: NewSecret(strings.Repeat("ї", 40))}},
		{"admin secret with a line break", APIOptions{IngressURL: "https://r.example/h", AdminSecret: NewSecret(strings.Repeat("a", 40) + "\n")}},
		{"admin secret in the key form", APIOptions{IngressURL: "https://r.example/h", AdminSecret: NewSecret(sampleKey)}},
		{"account check without client id", APIOptions{IngressURL: "https://r.example/h", AccountCheck: &AccountCheck{}}},
		{"invalid proxy", APIOptions{IngressURL: "https://r.example/h", TrustedProxies: []netip.Prefix{{}}}},
		{"mapped proxy shorter than /96", APIOptions{IngressURL: "https://r.example/h", TrustedProxies: []netip.Prefix{netip.MustParsePrefix("::ffff:0:0/95")}}},
		{"negative MaxKeys", APIOptions{IngressURL: "https://r.example/h", MaxKeys: -1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New(Options{AnyAccount: true, API: &tt.api})
			require.ErrorIs(t, err, ErrInvalidAPIOptions)
			assert.NotContains(t, err.Error(), "short-secret")
			assert.NotContains(t, err.Error(), sampleKey)
		})
	}
	_, err := New(Options{AnyAccount: true, API: &APIOptions{IngressURL: "http://localhost:8080/hook", AdminSecret: NewSecret(adminSecret)}})
	require.NoError(t, err, "a plain http ingress is the operator's choice")
}

func TestAPIOptionsMaskSecrets(t *testing.T) {
	o := Options{API: &APIOptions{
		IngressURL:   "https://relay.example/mono/path-secret",
		AdminSecret:  NewSecret(adminSecret),
		AccountCheck: &AccountCheck{ClientID: ownerID},
		StateFile:    "/var/lib/relay/state.json",
	}}
	for _, out := range []string{fmt.Sprintf("%v %+v %#v", o, o, *o.API), fmt.Sprint(o.API)} {
		assert.NotContains(t, out, adminSecret)
		assert.NotContains(t, out, "path-secret")
		assert.NotContains(t, out, ownerID)
		assert.NotContains(t, out, "/var/lib")
	}
}

// An answer the bank could not give holds only until the relay may ask
// again: five seconds later the same token is checked again.
func TestUnavailableAnswerIsKeptOnlyForTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		bank.down.Store(http.StatusServiceUnavailable)
		h := accountRelay(t, bank, nil).APIHandler()
		require.Equal(t, http.StatusServiceUnavailable, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		bank.down.Store(0)
		time.Sleep(bankCheckInterval)
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		assert.Equal(t, int32(2), bank.calls.Load())
	})
}

func TestBankRefusalIsKeptForAMinute(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		synctest.Test(t, func(t *testing.T) {
			bank := &fakeBank{}
			bank.down.Store(int32(status))
			h := accountRelay(t, bank, nil).APIHandler()
			require.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
			time.Sleep(bankCheckInterval)
			require.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
			assert.Equal(t, int32(1), bank.calls.Load(), "HTTP %d", status)
		})
	}
}

// ownerReader is an Options.Owner that answers with id, or with err.
type ownerReader struct {
	id    string
	delay time.Duration // before the answer
	err   error
	calls atomic.Int32
}

func (o *ownerReader) ClientInfo(context.Context) (*bank.ClientInfo, error) {
	o.calls.Add(1)
	time.Sleep(o.delay)
	if o.err != nil {
		return nil, o.err
	}

	return &bank.ClientInfo{ID: o.id}, nil
}

func ownerRelay(t *testing.T, bank *fakeBank, owner *ownerReader, clientID string, errs *[]error) *Relay {
	t.Helper()
	var mu sync.Mutex
	r, err := New(Options{
		Owner: owner,
		OnError: func(err error) {
			mu.Lock()
			defer mu.Unlock()
			if errs != nil {
				*errs = append(*errs, err)
			}
		},
		API: &APIOptions{
			IngressURL: "https://relay.example/mono/hook",
			AccountCheck: &AccountCheck{
				ClientID: clientID,
				Options:  []monobank.Option{monobank.WithHTTPClient(&http.Client{Transport: bank})},
			},
		},
	})
	require.NoError(t, err)

	return r
}

func TestClientIDComesFromOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		owner := &ownerReader{id: ownerID}
		h := ownerRelay(t, &fakeBank{}, owner, "", nil).APIHandler()
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
		time.Sleep(bankCheckInterval)
		assert.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", otherToken, "").Code)
		assert.Equal(t, int32(1), owner.calls.Load(), "the owner's clientId is read once")
	})
}

func TestClientIDThatAgreesWithOwnerIsAccepted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := ownerRelay(t, &fakeBank{}, &ownerReader{id: ownerID}, ownerID, nil).APIHandler()
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
	})
}

func TestClientIDThatIsNotTheOwnersRefusesAccountTokens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var errs []error
		bank := &fakeBank{}
		// ClientID names the account of otherToken; the relay serves ownerID.
		h := ownerRelay(t, bank, &ownerReader{id: ownerID}, "someone-else", &errs).APIHandler()
		for _, token := range []string{otherToken, ownerToken} {
			rec := call(t, h, http.MethodGet, "/relay/v1/whoami", token, "")
			assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
			time.Sleep(bankCheckInterval)
		}
		assert.Zero(t, bank.calls.Load(), "no token is checked while the two disagree")
		require.Len(t, errs, 1, "reported once")
		assert.NotContains(t, errs[0].Error(), ownerID)
		assert.NotContains(t, errs[0].Error(), "someone-else")
	})
}

func TestOwnerThatCannotBeReadGives503(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		owner := &ownerReader{err: errors.New("bank down")}
		h := ownerRelay(t, &fakeBank{}, owner, "", nil).APIHandler()
		rec := call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "")
		assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assert.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))

		owner.err = nil
		owner.id = ownerID
		time.Sleep(clientInfoInterval)
		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
	})
}

func TestValidKeyPassesALimitedAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		r := accountRelay(t, bank, nil)
		h := r.APIHandler()
		issued, err := r.IssueKey(context.Background(), KeyRequest{})
		require.NoError(t, err)
		const shared = "198.51.100.7:4000"
		for i := range failureLimit {
			require.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", wrongKey(i), "", shared).Code)
		}
		before := failureTimes(r.api, "198.51.100.7")

		assert.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", issued.Key.Reveal(), "", shared).Code,
			"a valid relay key is accepted from a limited address")
		for name, token := range map[string]string{
			"another wrong key": wrongKey(99),
			"the admin secret":  adminSecret,
			"the owner's token": ownerToken,
		} {
			assert.Equal(t, http.StatusTooManyRequests, call(t, h, http.MethodGet, "/relay/v1/whoami", token, "", shared).Code, name)
		}
		assert.Zero(t, bank.calls.Load(), "no bank call from a limited address")
		assert.Equal(t, before, failureTimes(r.api, "198.51.100.7"), "nothing more is counted")
	})
}

// A token the bank has accepted does not wait for the relay-wide interval
// between bank calls, even while other addresses use it.
func TestAcceptedTokenDoesNotWaitForTheInterval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bank := &fakeBank{}
		h := accountRelay(t, bank, nil).APIHandler()
		whoami := func(token, remote string) int {
			return call(t, h, http.MethodGet, "/relay/v1/whoami", token, "", remote).Code
		}
		const owner, first, second = "192.0.2.10:1", "198.51.100.1:1", "198.51.100.2:1"
		require.Equal(t, http.StatusOK, whoami(ownerToken, owner))
		time.Sleep(acceptedFor)

		require.Equal(t, http.StatusForbidden, whoami("unknown-1", first), "the first address uses the interval")
		require.Equal(t, http.StatusServiceUnavailable, whoami("unknown-2", second), "the second waits for it")
		assert.Equal(t, http.StatusOK, whoami(ownerToken, owner))
		assert.Equal(t, int32(3), bank.calls.Load(), "the bank was asked about the owner's token again")
		assert.Equal(t, http.StatusOK, whoami(ownerToken, owner))
		assert.Equal(t, int32(3), bank.calls.Load(), "the 10-minute answer still holds")

		time.Sleep(bankCheckInterval)
		assert.Equal(t, http.StatusForbidden, whoami("unknown-2", second), "the owner's check did not use the interval")
	})
}

func TestAcceptedTokenIsRememberedForADay(t *testing.T) {
	for _, tt := range []struct {
		after time.Duration
		want  int
	}{
		{24*time.Hour - time.Second, http.StatusOK},
		{24 * time.Hour, http.StatusServiceUnavailable},
	} {
		synctest.Test(t, func(t *testing.T) {
			h := accountRelay(t, &fakeBank{}, nil).APIHandler()
			require.Equal(t, http.StatusOK, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code)
			time.Sleep(tt.after)
			require.Equal(t, http.StatusForbidden, call(t, h, http.MethodGet, "/relay/v1/whoami", "unknown", "").Code)
			assert.Equal(t, tt.want, call(t, h, http.MethodGet, "/relay/v1/whoami", ownerToken, "").Code, "after %s", tt.after)
		})
	}
}

// Only a refusal forgets an accepted token: a bank that cannot answer
// says nothing about it.
func TestRefusalForgetsAnAcceptedToken(t *testing.T) {
	for _, tt := range []struct {
		bank, first, then int
	}{
		{http.StatusForbidden, http.StatusForbidden, http.StatusServiceUnavailable},
		{http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusOK},
	} {
		synctest.Test(t, func(t *testing.T) {
			bank := &fakeBank{}
			h := accountRelay(t, bank, nil).APIHandler()
			whoami := func(token string) int {
				return call(t, h, http.MethodGet, "/relay/v1/whoami", token, "").Code
			}
			require.Equal(t, http.StatusOK, whoami(ownerToken))
			time.Sleep(acceptedFor)
			bank.down.Store(int32(tt.bank))
			require.Equal(t, tt.first, whoami(ownerToken))
			bank.down.Store(0)

			time.Sleep(refusedFor)
			require.Equal(t, http.StatusForbidden, whoami("unknown"))
			assert.Equal(t, tt.then, whoami(ownerToken), "after HTTP %d from the bank", tt.bank)
		})
	}
}

func TestRememberedTokensAreBounded(t *testing.T) {
	var k knownTokens
	now := time.Unix(1_800_000_000, 0)
	digest := func(i int) [sha256.Size]byte { return sha256.Sum256([]byte{byte(i >> 8), byte(i)}) }
	for i := range maxKnownTokens {
		k.add(digest(i), now)
	}
	k.add(digest(0), now) // accepted again: now the newest
	k.add(digest(maxKnownTokens), now)
	assert.Len(t, k.byDigest, maxKnownTokens)
	assert.Equal(t, maxKnownTokens, k.byAge.Len())
	assert.False(t, k.has(digest(1), now), "the oldest is evicted")
	for _, i := range []int{0, 2, maxKnownTokens} {
		assert.True(t, k.has(digest(i), now), "token %d", i)
	}
}

// While the bank cannot answer about a token it accepted before, the relay
// asks once and then waits as long as the bank said, 5 s at least and 5
// minutes at most.
func TestBankOutageIsAskedAboutOncePerWait(t *testing.T) {
	for _, tt := range []struct {
		status     int
		retryAfter string
		wait       time.Duration
	}{
		{http.StatusTooManyRequests, "60", time.Minute},
		{http.StatusTooManyRequests, "1", 5 * time.Second},
		{http.StatusTooManyRequests, "3600", 5 * time.Minute},
		{http.StatusInternalServerError, "", 5 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			var errs []error
			bank := &fakeBank{retryAfter: tt.retryAfter}
			h := accountRelay(t, bank, &errs).APIHandler()
			whoami := func(token string) *httptest.ResponseRecorder {
				return call(t, h, http.MethodGet, "/relay/v1/whoami", token, "", "192.0.2.10:1")
			}
			require.Equal(t, http.StatusOK, whoami(ownerToken).Code)
			time.Sleep(acceptedFor)
			bank.down.Store(int32(tt.status))
			bank.calls.Store(0)

			start := time.Now()
			for range 100 {
				rec := whoami(ownerToken)
				require.Equal(t, http.StatusServiceUnavailable, rec.Code)
				require.Equal(t, "BANK_UNAVAILABLE", errCode(t, rec))
				left := int(math.Ceil((tt.wait - time.Since(start)).Seconds()))
				require.Equal(t, strconv.Itoa(left), rec.Header().Get("Retry-After"), "the time left")
				time.Sleep(10 * time.Millisecond)
			}
			assert.Equal(t, int32(1), bank.calls.Load(), "HTTP %d: one bank call", tt.status)
			assert.Len(t, errs, 1, "HTTP %d: one report", tt.status)

			bank.down.Store(0)
			require.Equal(t, http.StatusForbidden, whoami("unknown").Code, "another token does not wait for it")
			time.Sleep(tt.wait - time.Since(start) - time.Millisecond)
			require.Equal(t, http.StatusServiceUnavailable, whoami(ownerToken).Code)
			assert.Equal(t, int32(2), bank.calls.Load())
			time.Sleep(time.Millisecond)
			assert.Equal(t, http.StatusOK, whoami(ownerToken).Code, "after the wait the bank is asked again")
			assert.Equal(t, http.StatusOK, whoami(ownerToken).Code, "a successful answer ends the wait")
			assert.Equal(t, int32(3), bank.calls.Load())
		})
	}
}

// The read of the owner's client-info for the account check is shared
// with the rule for whose events are relayed, so it runs to its end when
// the request that started it is gone.
func TestOwnerReadOutlivesItsRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
				return ownerInfo(ctx)
			}
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Owner: info, API: &APIOptions{
			IngressURL: "https://relay.example/mono/hook",
			AccountCheck: &AccountCheck{
				Options: []monobank.Option{monobank.WithHTTPClient(&http.Client{Transport: &fakeBank{}})},
			},
		}}, l)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		defer cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/relay/v1/whoami", nil)
		req.Header.Set("X-Token", "unknown")
		r.APIHandler().ServeHTTP(httptest.NewRecorder(), req)
		require.Error(t, ctx.Err(), "the client is gone by now")

		assert.True(t, relayed(t, r, l, stmt("card", "1", -1)), "the owner's event is relayed")
		assert.Equal(t, int32(1), info.reads.Load(), "by the read the request started")
	})
}

// A read that never ends is still bounded.
func TestOwnerReadForTheCheckIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			<-ctx.Done()

			return nil, ctx.Err()
		}}
		o := newOwner(info)
		start := time.Now()
		_, ok, problem := o.clientID(context.Background())
		assert.False(t, ok)
		require.EqualError(t, problem, reportClientID)
		assert.Equal(t, bankCheckTimeout, time.Since(start))
	})
}

func TestAccountCheckReportsConfiguration(t *testing.T) {
	for message, opt := range map[string]monobank.Option{
		"invalid User-Agent": monobank.WithUserAgent("MARK\n"),
		"invalid base URL":   monobank.WithBaseURL("https://invalid%MARK"),
		"insecure base URL":  monobank.WithBaseURL("http://MARK.example"),
	} {
		t.Run(message, func(t *testing.T) {
			c, err := newAccountCheck(&AccountCheck{ClientID: ownerID, Options: []monobank.Option{opt}}, nil)
			require.NoError(t, err)
			outcome, _, _, problem := c.ask(t.Context(), ownerToken, ownerID)
			require.Equal(t, checkUnavailable, outcome)
			require.ErrorContains(t, problem, message)
			assert.NotContains(t, problem.Error(), "MARK")
			assert.NotContains(t, problem.Error(), ownerToken)
			assert.True(t, c.pausedUntil.IsZero())
		})
	}
}

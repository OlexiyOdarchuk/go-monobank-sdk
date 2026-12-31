package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	reportAccounts = "relay: the owner's accounts could not be read from client-info; " +
		"events of accounts not known yet are not relayed until a later read: down"
	reportAccountsSlow = "relay: reading the owner's accounts from client-info took too long; " +
		"events of accounts not known yet are not relayed until a later read"
	reportClientID = "relay: the owner's clientId could not be read from client-info; " +
		"account tokens cannot be checked until a later read"
	reportMismatch = "relay: AccountCheck.ClientID is not the clientId of Options.Owner; " +
		"account tokens are refused"
	reportUnreached = "relay: the bank could not be reached to check an account token"
)

// hookRelay is a relay with a target, an owner whose card is known, and
// the account-token check. id is the owner's clientId the relay has read,
// "" for none; later reads fail with "down".
func hookRelay(t *testing.T, hook func(error), id, clientID string, fake *fakeBank) *Relay {
	t.Helper()
	info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) { return nil, errors.New("down") }}
	r := newRelay(t, Options{Owner: info, OnError: hook, API: &APIOptions{
		IngressURL: "https://relay.example/hook",
		AccountCheck: &AccountCheck{ClientID: clientID, Options: []monobank.Option{
			monobank.WithHTTPClient(&http.Client{Transport: fake}),
		}},
	}}, &attemptLog{answer: answerWith(ok200)})
	r.accounts.owner.remember(&bank.ClientInfo{ID: id, Accounts: bank.Accounts{{AccountID: "card"}}})

	return r
}

// checkToken asks whoami with token, and gives up after a second.
func checkToken(r *Relay, token string) *httptest.ResponseRecorder {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/relay/v1/whoami", http.NoBody)
	req.Header.Set("X-Token", token)
	rec := httptest.NewRecorder()
	r.APIHandler().ServeHTTP(rec, req)

	return rec
}

// queued forwards an event of the known card and reports whether it was
// queued for the target.
func queued(t *testing.T, r *Relay) error {
	t.Helper()
	count := func() int {
		s := r.Targets()[0]

		return s.Queued + s.InFlight + int(s.Delivered)
	}
	before := count()
	if err := r.Forward(context.Background(), delivery(t, stmt("card", "known", -1))); err != nil {
		return err
	}
	if count() != before+1 {
		return errors.New("the event of a known account was not queued")
	}

	return nil
}

// checked makes an account-token request, which must be answered rather
// than given up. Call it in a bubble: on the real clock a slow machine looks
// like a check that waited.
func checked(r *Relay, token string) error {
	start := time.Now()
	rec := checkToken(r, token)
	if took := time.Since(start); took >= time.Second {
		return fmt.Errorf("the check waited %s", took)
	}
	if rec.Code != http.StatusServiceUnavailable {
		return fmt.Errorf("HTTP %d", rec.Code)
	}

	return nil
}

// stuckGuard ends a test in a bubble that hangs, in real time.
const stuckGuard = time.Minute

// onFakeClock runs f in a synctest bubble. There a check that waits for a
// lock it can give up on (a channel) takes its whole second, and any other
// takes no time, however slow the machine is. A goroutine that waits for a
// mutex or a sync.Once is not idle for synctest: the fake clock stands still,
// no guard inside the bubble fires, and the test hangs. stuckGuard says so
// before the -timeout of go test does.
func onFakeClock(t *testing.T, f func(t *testing.T)) {
	t.Helper()
	name := t.Name()
	stuck := time.AfterFunc(stuckGuard, func() { panic(name + ": stuck, a mutex is held while OnError runs") })
	defer stuck.Stop()
	synctest.Test(t, f)
}

// lockSites are the reports about the owner's client-info and the
// account-token check. cause reports once; none of the locks its
// goroutine took may be held then.
var lockSites = []struct {
	name, report string
	make         func(t *testing.T, hook func(error)) (*Relay, func())
}{
	{"the owner's accounts", reportAccounts, func(t *testing.T, hook func(error)) (*Relay, func()) {
		fake := &fakeBank{}
		fake.unreached.Store(true)
		r := hookRelay(t, hook, "", "", fake)

		return r, func() { _ = r.Forward(context.Background(), delivery(t, stmt("new", "tx", -1))) }
	}},
	{"the owner's clientId", reportClientID, func(t *testing.T, hook func(error)) (*Relay, func()) {
		r := hookRelay(t, hook, "", "", &fakeBank{})

		return r, func() { checkToken(r, ownerToken) }
	}},
	{"another clientId", reportMismatch, func(t *testing.T, hook func(error)) (*Relay, func()) {
		r := hookRelay(t, hook, ownerID, "another", &fakeBank{})

		return r, func() { checkToken(r, ownerToken) }
	}},
	{"an account-token check", reportUnreached, func(t *testing.T, hook func(error)) (*Relay, func()) {
		fake := &fakeBank{}
		fake.unreached.Store(true)
		r := hookRelay(t, hook, ownerID, "", fake)

		return r, func() { checkToken(r, ownerToken) }
	}},
}

var lockedWork = []struct {
	name string
	do   func(t *testing.T, r *Relay) error
}{
	{"an event of a known account", queued},
	{"a check of the same token", func(_ *testing.T, r *Relay) error { return checked(r, ownerToken) }},
	{"a check of another token", func(_ *testing.T, r *Relay) error { return checked(r, otherToken) }},
}

// While OnError blocks, other events and account-token checks go on.
func TestBlockedOnErrorHoldsUpNoOtherWork(t *testing.T) {
	for _, site := range lockSites {
		for _, work := range lockedWork {
			t.Run(site.name+"/"+work.name, func(t *testing.T) {
				onFakeClock(t, func(t *testing.T) {
					entered, release := make(chan error, 1), make(chan struct{})
					letGo := sync.OnceFunc(func() { close(release) })
					t.Cleanup(letGo)
					var calls atomic.Int32
					r, cause := site.make(t, func(err error) {
						if calls.Add(1) == 1 {
							entered <- err
							<-release
						}
					})
					caused := make(chan struct{})
					go func() { defer close(caused); cause() }()
					select {
					case err := <-entered:
						require.EqualError(t, err, site.report)
					case <-time.After(hookGuard):
						require.FailNow(t, "no report")
					}

					worked := make(chan struct{})
					var err error
					go func() { defer close(worked); err = work.do(t, r) }()
					returned(t, worked, work.name)
					require.NoError(t, err)
					letGo()
					returned(t, caused, "the call that reported")
					assert.Equal(t, int32(1), calls.Load(), "reported once")
					shutdownNow(t, r)
				})
			})
		}
	}
}

// OnError may use the relay it reports about.
func TestOnErrorMayCallTheRelay(t *testing.T) {
	for _, site := range lockSites {
		for _, work := range lockedWork {
			t.Run(site.name+"/"+work.name, func(t *testing.T) {
				onFakeClock(t, func(t *testing.T) {
					var r *Relay
					var calls atomic.Int32
					var report, err error
					r, cause := site.make(t, func(e error) {
						if calls.Add(1) == 1 {
							report, err = e, work.do(t, r)
						}
					})
					caused := make(chan struct{})
					go func() { defer close(caused); cause() }()
					returned(t, caused, "the call whose OnError calls the relay")
					require.EqualError(t, report, site.report)
					require.NoError(t, err)
					assert.Equal(t, int32(1), calls.Load(), "reported once")
					shutdownNow(t, r)
				})
			})
		}
	}
}

// Of checks that meet a ClientID that is not the owner's at the same time
// one reports it, and the others do not wait for that report.
func TestMismatchIsReportedOnceByConcurrentChecks(t *testing.T) {
	const checks = 8 // under the limit of failed credentials
	release := make(chan struct{})
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(letGo)
	var log errs
	r := hookRelay(t, func(err error) { log.add(err); <-release }, ownerID, "another", &fakeBank{})
	codes := make(chan int, checks)
	start := make(chan struct{})
	for i := range checks {
		go func() {
			<-start
			codes <- checkToken(r, fmt.Sprint("token-", i)).Code
		}()
	}
	close(start)
	guard := time.After(hookGuard)
	for i := range checks {
		if i == checks-1 {
			letGo() // the last one is in OnError
		}
		select {
		case code := <-codes:
			assert.Equal(t, http.StatusServiceUnavailable, code)
		case <-guard:
			require.FailNow(t, "a check waits for the report of another")
		}
	}
	assert.Equal(t, reportMismatch+"\n", log.text())
	checkToken(r, ownerToken)
	assert.Equal(t, reportMismatch+"\n", log.text(), "nor is it reported later")
}

// Each problem is reported once, in the order they were met, before the
// call that met it returns.
func TestOwnerReportsKeepTheirOrderAndText(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log errs
		r := hookRelay(t, log.add, "", "another", &fakeBank{})
		info, ok := r.accounts.owner.reader.(*fakeInfo)
		require.True(t, ok)
		want := ""
		event := func() {
			require.NoError(t, r.Forward(context.Background(), delivery(t, stmt("new", "tx", -1))))
		}
		check := func() { assert.Equal(t, http.StatusServiceUnavailable, checkToken(r, ownerToken).Code) }

		event()
		want += reportAccounts + "\n"
		assert.Equal(t, want, log.text())
		event() // no read, but this event is not relayed either
		want += reportNotDue + "\n"
		check()
		assert.Equal(t, want, log.text())

		time.Sleep(clientInfoInterval)
		down := info.answer
		info.answer = func(ctx context.Context) (*bank.ClientInfo, error) { <-ctx.Done(); return nil, ctx.Err() }
		event()
		want += reportAccountsSlow + "\n"
		assert.Equal(t, want, log.text())

		time.Sleep(clientInfoInterval)
		info.answer = down
		check()
		want += reportClientID + "\n"
		assert.Equal(t, want, log.text())
		check()
		assert.Equal(t, want, log.text())

		time.Sleep(clientInfoInterval)
		info.answer = func(context.Context) (*bank.ClientInfo, error) { return &bank.ClientInfo{ID: ownerID}, nil }
		check()
		want += reportMismatch + "\n"
		assert.Equal(t, want, log.text())
		check()
		assert.Equal(t, want, log.text())
	})
}

func TestAccountTokenReportsKeepTheirText(t *testing.T) {
	for _, tt := range []struct {
		name, report string
		set          func(*fakeBank)
	}{
		{"unreached", reportUnreached, func(b *fakeBank) { b.unreached.Store(true) }},
		{"status", "relay: the bank could not check an account token: HTTP 502",
			func(b *fakeBank) { b.down.Store(http.StatusBadGateway) }},
		{"page", "relay: the bank could not check an account token: HTTP 403 with a page, not an answer of its API",
			func(b *fakeBank) { b.page.Store(&bankPage{http.StatusForbidden, "text/html", blockPage}) }},
		{"no clientId", "relay: the bank's client-info answer has no clientId",
			func(b *fakeBank) { b.page.Store(&bankPage{http.StatusOK, "application/json", `{}`}) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log errs
				fake := &fakeBank{}
				tt.set(fake)
				r := hookRelay(t, log.add, ownerID, "", fake)
				for range 2 { // the second finds the answer kept
					assert.Equal(t, http.StatusServiceUnavailable, checkToken(r, ownerToken).Code)
					assert.Equal(t, tt.report+"\n", log.text())
				}
				assert.Equal(t, int32(1), fake.calls.Load())
			})
		})
	}
}

// A pause that starts while OnError runs still counts in the Retry-After
// of the check that reported.
func TestPauseDuringTheReportIsInRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBank{retryAfter: "60"}
		fake.unreached.Store(true)
		var r *Relay
		var calls atomic.Int32
		r = hookRelay(t, func(error) {
			if calls.Add(1) > 1 {
				return
			}
			time.Sleep(bankCheckInterval) // until the bank may be asked again
			fake.unreached.Store(false)
			fake.page.Store(&bankPage{http.StatusForbidden, "text/html", blockPage})
			assert.Equal(t, "60", checkToken(r, otherToken).Header().Get("Retry-After"))
		}, ownerID, "", fake)
		assert.Equal(t, "60", checkToken(r, ownerToken).Header().Get("Retry-After"))
		assert.Equal(t, int32(2), calls.Load())
	})
}

// A check of the same token asks the bank again once the kept answer has
// expired, though OnError of the first check still runs.
func TestExpiredAnswerIsAskedAgainDuringTheReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fake := &fakeBank{}
		fake.unreached.Store(true)
		release := make(chan struct{})
		var calls atomic.Int32
		r := hookRelay(t, func(error) {
			if calls.Add(1) == 1 {
				<-release
			}
		}, ownerID, "", fake)
		go checkToken(r, ownerToken)
		synctest.Wait()
		require.Equal(t, int32(1), calls.Load(), "the first check is in OnError")
		time.Sleep(bankCheckInterval)
		fake.unreached.Store(false)
		assert.Equal(t, http.StatusOK, checkToken(r, ownerToken).Code)
		close(release)
	})
}

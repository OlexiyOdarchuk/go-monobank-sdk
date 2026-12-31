package relay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// fakeInfo is a ClientInfoReader.
type fakeInfo struct {
	reads  atomic.Int32
	answer func(ctx context.Context) (*bank.ClientInfo, error)
}

func (f *fakeInfo) ClientInfo(ctx context.Context) (*bank.ClientInfo, error) {
	f.reads.Add(1)

	return f.answer(ctx)
}

func ownerInfo(context.Context) (*bank.ClientInfo, error) {
	return &bank.ClientInfo{
		Accounts: bank.Accounts{{AccountID: "card"}},
		Jars:     bank.Jars{{ID: "jar"}},
		ManagedClients: bank.ManagedClients{{
			ID: "fop-client", Accounts: bank.Accounts{{AccountID: "fop"}},
		}},
	}, nil
}

func relayed(t *testing.T, r *Relay, l *attemptLog, body string) bool {
	t.Helper()
	before := l.count()
	require.NoError(t, r.Forward(context.Background(), delivery(t, body)))
	synctest.Wait()

	return l.count() > before
}

func TestOnlyTheOwnersAccountsAndListedOnesAreRelayed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: ownerInfo}
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Owner: info, Accounts: []string{"shared"}}, l)

		assert.True(t, relayed(t, r, l, stmt("card", "1", -1)))
		assert.True(t, relayed(t, r, l, stmt("jar", "2", 1)))
		assert.Equal(t, int32(1), info.reads.Load())
		// Listed: no read.
		assert.True(t, relayed(t, r, l, stmt("shared", "3", 1)))
		// A managed client's FOP account is someone else's; the read was
		// under a minute ago, so there is none now.
		assert.False(t, relayed(t, r, l, stmt("fop", "4", 1)))
		assert.Equal(t, int32(1), info.reads.Load())

		// A minute later an unknown id is read for once, then remembered.
		time.Sleep(61 * time.Second)
		assert.False(t, relayed(t, r, l, stmt("theirs", "5", 1)))
		assert.Equal(t, int32(2), info.reads.Load())
		time.Sleep(61 * time.Second)
		assert.False(t, relayed(t, r, l, stmt("theirs", "6", 1)))
		assert.Equal(t, int32(2), info.reads.Load(), "a known stranger costs no read")
		// A new jar shows up in the next read.
		info.answer = func(ctx context.Context) (*bank.ClientInfo, error) {
			ci, err := ownerInfo(ctx)
			ci.Jars = append(ci.Jars, bank.Jar{ID: "new-jar"})
			return ci, err
		}
		assert.True(t, relayed(t, r, l, stmt("new-jar", "7", 1)))
		assert.Equal(t, int32(3), info.reads.Load())
	})
}

func TestEventsWithoutAReadableAccountNeedAnyAccount(t *testing.T) {
	bodies := []string{
		stmt("", "1", -1),
		`{"type":"StatementItem","data":{"statementItem":{"id":"2"}}}`,
		`{"type":"StatementItem","data":{"account":"card","account":"card","statementItem":{"id":"3"}}}`,
		`{"type":"StatementItem","data":{"account":7,"statementItem":{"id":"4"}}}`,
		`{"type":"Future","data":{"account":"card"}}`,
	}
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: ownerInfo}
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Owner: info, Accounts: []string{"card"}}, l)
		for _, body := range bodies {
			assert.False(t, relayed(t, r, l, body), body)
		}
		assert.Zero(t, info.reads.Load())

		l = &attemptLog{answer: answerWith(ok200)}
		r = newRelay(t, Options{AnyAccount: true, Owner: info}, l)
		for _, body := range bodies {
			assert.True(t, relayed(t, r, l, body), body)
		}
		assert.Zero(t, info.reads.Load())
	})
}

func TestUnreadableClientInfoRelaysNothingNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
			return nil, errors.New("HTTP 429")
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.False(t, relayed(t, r, l, stmt("card", "1", -1)))
		assert.Contains(t, log.text(), "HTTP 429")
		assert.NotContains(t, log.text(), "card")
	})
}

// A read that failed by the client's own, shorter timeout is not the 3 s
// running out.
func TestClientInfoTimeoutOfTheClientIsReportedAsItIs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(context.Context) (*bank.ClientInfo, error) {
			return nil, fmt.Errorf("client timeout: %w", context.DeadlineExceeded)
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.False(t, relayed(t, r, l, stmt("card", "1", -1)))
		assert.Contains(t, log.text(), "client timeout")
		assert.NotContains(t, log.text(), "took too long")
	})
}

// A limiter that refuses a wait past the 3 s reads as them running out.
func TestClientInfoRefusedByTheLimiterTookTooLong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spent := monobank.NewLimiter(time.Minute, 1)
		require.NoError(t, spent.Wait(t.Context()))
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			return nil, fmt.Errorf("client-info: %w", spent.Wait(ctx))
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		start := time.Now()
		assert.False(t, relayed(t, r, l, stmt("card", "1", -1)))
		assert.Less(t, time.Since(start), accountsWait)
		assert.Contains(t, log.text(), "took too long")
	})
}

// A pause that was refused after a failure is reported with that failure.
func TestClientInfoFailureBeforeARefusedWaitIsReported(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		spent := monobank.NewLimiter(time.Minute, 1)
		require.NoError(t, spent.Wait(t.Context()))
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			return nil, fmt.Errorf("%w: %w", spent.Wait(ctx), errors.New("connection reset"))
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)
		assert.False(t, relayed(t, r, l, stmt("card", "1", -1)))
		assert.Contains(t, log.text(), "connection reset")
		assert.NotContains(t, log.text(), "took too long")
	})
}

func TestClientInfoIsWaitedForUntilThreeSecondsAfterArrival(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: func(ctx context.Context) (*bank.ClientInfo, error) {
			<-ctx.Done()
			return nil, fmt.Errorf("client-info: %w", ctx.Err())
		}}
		l := &attemptLog{answer: answerWith(ok200)}
		var log errs
		r := newRelay(t, Options{Owner: info, OnError: log.add}, l)

		d := delivery(t, stmt("card", "1", -1))
		d.Arrived = time.Now().Add(-2 * time.Second) // the key took 2 s
		start := time.Now()
		require.NoError(t, r.Forward(context.Background(), d))
		assert.Equal(t, time.Second, time.Since(start))
		assert.Equal(t, reportLate+"\n", log.text())

		// A second delivery waiting for the first one's read stops waiting
		// 3 s after it arrived too.
		time.Sleep(time.Minute)
		first := delivery(t, stmt("card", "2", -1))
		done := make(chan struct{})
		go func() {
			defer close(done)
			assert.NoError(t, r.Forward(context.Background(), first))
		}()
		synctest.Wait()
		second := delivery(t, stmt("card", "3", -1))
		start = time.Now()
		require.NoError(t, r.Forward(context.Background(), second))
		assert.Equal(t, 3*time.Second, time.Since(start))
		<-done
		assert.Zero(t, l.count())
		shutdownNow(t, r)
	})
}

// A reader of the caller's own may retry a 429, so what it returns when the
// time runs out holds both the deadline and the bank's answer. The report
// names the answer: that is what the program's owner can act on.
func TestUnreadableClientInfoNamesTheAnswerNotTheDeadline(t *testing.T) {
	for name, retryAfter := range map[string]string{"pause refused": "20", "waiting for the limiter": ""} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				info := personal.New("tok",
					monobank.WithRateLimiter(monobank.NewLimiter(time.Minute, 1)),
					monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
						rec := httptest.NewRecorder()
						if retryAfter != "" {
							rec.Header().Set("Retry-After", retryAfter)
						}
						rec.WriteHeader(http.StatusTooManyRequests)

						return rec.Result(), nil
					})))
				l := &attemptLog{answer: answerWith(ok200)}
				var log errs
				r := newRelay(t, Options{Owner: &ownReader{Client: info}, OnError: log.add}, l)

				assert.False(t, relayed(t, r, l, stmt("card", "1", -1)))
				assert.Contains(t, log.text(), "HTTP 429")
				assert.NotContains(t, log.text(), "took too long")
			})
		})
	}
}

type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewChecksTargetsAndAccounts(t *testing.T) {
	for _, c := range []struct {
		name string
		opts Options
		want error
	}{
		{"empty URL", Options{AnyAccount: true, Targets: []Target{{}}}, ErrInvalidTarget},
		{"not a URL", Options{AnyAccount: true, Targets: []Target{{URL: "::secret"}}}, ErrInvalidTarget},
		{"relative", Options{AnyAccount: true, Targets: []Target{{URL: "/secret"}}}, ErrInvalidTarget},
		{"ftp", Options{AnyAccount: true, Targets: []Target{{URL: "ftp://h/secret"}}}, ErrInvalidTarget},
		{"user info", Options{AnyAccount: true, Targets: []Target{{URL: "https://u:p@h/secret"}}}, ErrInvalidTarget},
		{"fragment", Options{AnyAccount: true, Targets: []Target{{URL: "https://h/secret#x"}}}, ErrInvalidTarget},
		{"http elsewhere", Options{AnyAccount: true, Targets: []Target{{URL: "http://budget:8080/secret"}}}, ErrInvalidTarget},
		{"bad filter", Options{AnyAccount: true, Targets: []Target{{URL: "https://h/secret", Filter: Filter{Accounts: []string{}}}}}, ErrInvalidTarget},
		{"no accounts", Options{Targets: []Target{{URL: "https://h/secret"}}}, ErrInvalidAccounts},
		{"empty id", Options{Accounts: []string{"a", ""}, Targets: []Target{{URL: "https://h/secret"}}}, ErrInvalidAccounts},
		{"ok: https", Options{Accounts: []string{"a"}, Targets: []Target{{URL: "https://h/secret"}}}, nil},
		{"ok: loopback http", Options{AnyAccount: true, Targets: []Target{{URL: "http://127.0.0.1:8080/secret"}, {URL: "http://localhost/secret"}, {URL: "http://LOCALHOST/other"}}}, nil},
		{"ok: http allowed", Options{AnyAccount: true, Targets: []Target{{URL: "http://budget:8080/secret", AllowInsecure: true}}}, nil},
		{"ok: no targets", Options{}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := New(c.opts)
			if c.want == nil {
				require.NoError(t, err)
				require.NoError(t, r.Shutdown(context.Background()))

				return
			}
			require.ErrorIs(t, err, c.want)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestLogValuesHidePathsAndAccounts(t *testing.T) {
	opts := Options{
		Accounts: []string{"account-id-1"},
		Targets: []Target{{
			URL:    "https://budget.example/hook/secret-path?token=secret-query",
			Filter: Filter{Accounts: []string{"account-id-2"}},
		}},
	}
	r, err := New(opts)
	require.NoError(t, err)
	defer func() { _ = r.Shutdown(context.Background()) }()
	for _, v := range []any{opts, opts.Targets[0], r} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			s := fmt.Sprintf(verb, v)
			for _, secret := range []string{"secret-path", "secret-query", "account-id-1", "account-id-2"} {
				assert.NotContains(t, s, secret, verb)
			}
			assert.True(t, strings.Contains(s, "budget.example"), s)
		}
	}
}

// An account that is missing, a number, null or a number nothing can
// hold is no account: no client-info read, not relayed.
func TestUnreadableAccountsCauseNoRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		info := &fakeInfo{answer: ownerInfo}
		l := &attemptLog{answer: answerWith(ok200)}
		r := newRelay(t, Options{Owner: info}, l)
		for _, account := range []string{``, `"account":42,`, `"account":null,`, `"account":1e400,`, `"account":"",`,
			`"account":"\ud800",`, "\"account\":\"\xff\","} {
			body := `{"type":"StatementItem","data":{` + account + `"statementItem":{"id":"1","amount":-1}}}`
			assert.False(t, relayed(t, r, l, body), body)
		}
		assert.Zero(t, info.reads.Load())
	})
}

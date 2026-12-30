package relay

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// The real client as Options.Owner, whose answer has no clientId: no account
// token is accepted, the reason is reported, and the bank is asked once in
// the 60 s of its limit, however many requests and events come.
func TestOwnerAnswerWithoutClientID(t *testing.T) {
	var reads atomic.Int32
	owner := personal.New("owner-token", monobank.WithHTTPDoer(doerFunc(func(r *http.Request) (*http.Response, error) {
		reads.Add(1)
		rec := httptest.NewRecorder()
		_, _ = rec.WriteString(`{"accounts":[{"id":"card"}]}`)
		res := rec.Result()
		res.Request = r

		return res, nil
	})))

	t.Run("token check", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			reads.Store(0)
			var log errs
			fake := &fakeBank{}
			r := newRelay(t, Options{Owner: owner, OnError: log.add, API: &APIOptions{
				IngressURL: "https://relay.example/hook",
				AccountCheck: &AccountCheck{Options: []monobank.Option{
					monobank.WithHTTPClient(&http.Client{Transport: fake}),
				}},
			}}, &attemptLog{answer: answerWith(ok200)})
			for range 3 {
				assert.Equal(t, http.StatusServiceUnavailable, checkToken(r, ownerToken).Code)
			}
			assert.EqualValues(t, 1, reads.Load())
			assert.Zero(t, fake.calls.Load(), "the token is not sent before the owner is known")
			assert.Equal(t, "relay: the owner's clientId could not be read from client-info; "+
				"account tokens cannot be checked until a later read\n", log.text())
		})
	})
	t.Run("events", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			reads.Store(0)
			var log errs
			l := &attemptLog{answer: answerWith(ok200)}
			r := newRelay(t, Options{
				Owner: owner, OnError: log.add, Targets: []Target{{URL: "https://one.example/"}},
			}, l)
			for _, id := range []string{"1", "2", "3"} {
				require.False(t, relayed(t, r, l, stmt("card", id, -1)))
			}
			assert.EqualValues(t, 1, reads.Load())
			assert.Contains(t, log.text(), "the response has no clientId")
		})
	})
}

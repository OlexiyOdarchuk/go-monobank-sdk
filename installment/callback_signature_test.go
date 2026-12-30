package installment

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every path starts after the signature: a callback that does not verify is
// refused whatever its body, and nothing but OnError hears of it.
func TestCallbackHandler_nothingBeforeTheSignature(t *testing.T) {
	other, err := New("another_store", "another secret")
	require.NoError(t, err)
	good := cbClient(t)
	const order = `{"order_id":"o-1","state":"SUCCESS","order_sub_state":"ACTIVE"}`
	for name, body := range map[string]string{"callback": order, "not a callback": `{}`, "not JSON": `{oops`} {
		for forgery, sign := range map[string]string{
			"missing":                 "",
			"wrong":                   "AAAA" + good.Sign([]byte(body))[4:],
			"of another store":        other.Sign([]byte(body)),
			"valid over another body": good.Sign([]byte(body + " ")),
		} {
			t.Run(name+"/"+forgery, func(t *testing.T) {
				var log errorLog
				claims := newSharedClaims()
				h, err := NewCallbackHandler(CallbackHandlerOptions{
					Client: good, DedupClaim: claims, OnError: log.add,
					OnEvent: func(context.Context, *OrderStateInfo) error { t.Error("OnEvent called"); return nil },
				})
				require.NoError(t, err)
				locked := 0
				h.inflight.OnLock = func(string) { locked++ }
				srv := httptest.NewServer(h)
				defer srv.Close()
				r := cbRequest(t.Context(), body, sign)
				req, err := http.NewRequest(http.MethodPost, srv.URL, strings.NewReader(body))
				require.NoError(t, err)
				req.Header = r.Header
				res, err := srv.Client().Do(req)
				require.NoError(t, err)
				require.NoError(t, res.Body.Close())
				assert.Equal(t, http.StatusUnauthorized, res.StatusCode)
				assert.Empty(t, claims.state, "the deduper was asked")
				assert.Zero(t, locked, "the callback took a place in the queue")
				assert.Len(t, log.all(), 1)
			})
		}
	}
}

// OnError hears of a panic, which then goes on to net/http.
func TestCallbackHandler_panicIsReported(t *testing.T) {
	var log errorLog
	c := cbClient(t)
	h, err := NewCallbackHandler(CallbackHandlerOptions{
		Client: c, OnError: log.add,
		OnEvent: func(context.Context, *OrderStateInfo) error { panic("SECRET") },
	})
	require.NoError(t, err)
	body := `{"order_id":"o-1","state":"SUCCESS","order_sub_state":"ACTIVE"}`
	assert.PanicsWithValue(t, "SECRET", func() { serve(h, cbRequest(t.Context(), body, c.Sign([]byte(body)))) })
	require.Len(t, log.all(), 1)
	assert.Equal(t, "installment: a function of the application panicked", log.all()[0].Error())
}

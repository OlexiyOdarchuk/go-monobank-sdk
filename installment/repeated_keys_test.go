package installment

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepeatedKeyIsNoCallback(t *testing.T) {
	for body, reason := range map[string]string{
		`{"order_id":"o","state":"FAIL","state":"SUCCESS"}`:                  "state: repeated",
		`{"order_id":"o","state":"SUCCESS","State":"FAIL"}`:                  "state: repeated",
		`{"order_id":"o","state":"SUCCESS","order_id":"o"}`:                  "order_id: repeated",
		`{"order_id":"o","state":"SUCCESS","PRIVATE":1,"PRIVATE":2}`:         "the body has a key twice",
		`{"order_id":"o","state":"SUCCESS","n":{"PRIVATE":1,"PRIVATE":2}}`:   "the body has a key twice",
		`{"order_id":"o","state":"SUCCESS","n":[{"PRIVATE":1,"PRIVATE":2}]}`: "the body has a key twice",
	} {
		info, err := ParseCallback([]byte(body))
		require.ErrorIs(t, err, ErrIncompleteResponse, body)
		assert.Nil(t, info)
		assert.ErrorContains(t, err, "parse callback: "+reason, body)
		assert.NotContains(t, err.Error(), "PRIVATE")

		var log errorLog
		c, dedup := cbClient(t), NewMemoryDeduper(8)
		h, err := NewCallbackHandler(CallbackHandlerOptions{
			Client: c, Dedup: dedup, OnError: log.add,
			OnEvent: func(context.Context, *OrderStateInfo) error {
				t.Errorf("OnEvent called: %s", body)

				return nil
			},
		})
		require.NoError(t, err)
		assert.Equal(t, http.StatusUnauthorized, serve(h, cbRequest(context.Background(), body, c.Sign([]byte(body+" ")))).Code)
		assert.Equal(t, http.StatusBadRequest, post(h, c, body), body)
		require.Len(t, log.all(), 2)
		require.ErrorIs(t, log.all()[0], ErrCallbackSignatureMismatch)
		require.ErrorIs(t, log.all()[1], ErrIncompleteResponse)
		assert.Zero(t, dedup.Len())
	}
	info, err := ParseCallback([]byte(`{"order_id":"o","state":"SUCCESS","n":{"state":1,"in":[{"x":1},{"x":1}]},"N":1}`))
	require.NoError(t, err)
	assert.Equal(t, StateSuccess, info.State)
}

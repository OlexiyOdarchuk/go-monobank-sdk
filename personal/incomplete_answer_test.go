package personal

import (
	"context"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

func TestClientInfo_withoutClientID(t *testing.T) {
	for _, body := range []string{`{}`, `null`, `{"clientId":null,"name":"MARK"}`, `{"clientId":""}`, `{"clientId":" "}`} {
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		info, err := c.ClientInfo(t.Context())
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, body)
		assert.ErrorContains(t, err, "clientId")
		assert.NotContains(t, err.Error(), "MARK")
		// What the answer had is returned beside the error.
		require.NotNil(t, info, body)
		assert.Equal(t, strings.Contains(body, "MARK"), info.Name == "MARK", body)
	}
}

// A null page is an error of the single call and ends a walk with the rows
// of the windows before it kept.
func TestTransactions_null(t *testing.T) {
	var hits atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) == 2 {
			_, _ = w.Write([]byte(`[{"id":"a","time":1703000000,"amount":1}]`))

			return
		}
		_, _ = w.Write([]byte(`null`))
	})
	from := time.Unix(1_700_000_000, 0)

	txs, err := c.Transactions(t.Context(), "0", from, from.Add(time.Hour))
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	assert.Nil(t, txs)

	txs, err = c.TransactionsRange(t.Context(), "0", from, from.Add(40*24*time.Hour))
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	assert.Len(t, txs, 1)
}

// The spec: "31 доба + 1 година (2682000 секунд)". The corporate spec of
// the same route: "to не більший за from" is a 400.
func TestTransactions_period(t *testing.T) {
	from := time.Unix(1_700_000_000, 0)
	for name, tc := range map[string]struct {
		from, to time.Time
		ok       bool
	}{
		"one second":                    {from, from.Add(time.Second), true},
		"2682000 s":                     {from, from.Add(2_682_000 * time.Second), true},
		"2682000 s and a part of a one": {from, from.Add(2_682_000*time.Second + 999*time.Millisecond), true},
		"2682001 s":                     {from, from.Add(2_682_001 * time.Second), false},
		"equal":                         {from, from, false},
		"within one second":             {from, from.Add(999 * time.Millisecond), false},
		"reversed":                      {from, from.Add(-time.Second), false},
		"past the range of int64":       {time.Unix(math.MinInt64/2-10, 0), time.Unix(math.MaxInt64/2+10, 0), false},
		"open end, however long":        {time.Unix(1, 0), time.Time{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write([]byte(`[]`))
			})
			_, err := c.Transactions(context.Background(), "0", tc.from, tc.to)
			if tc.ok {
				require.NoError(t, err)
				assert.EqualValues(t, 1, hits.Load())

				return
			}
			require.ErrorIs(t, err, bank.ErrInvalidTimeRange)
			assert.Zero(t, hits.Load())
		})
	}
}

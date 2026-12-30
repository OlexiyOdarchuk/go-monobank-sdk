package personal

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathidtest"
)

// #401: an empty account id is refused before any request is made, by
// the single call and by both range helpers. The id "0" is the default
// account and goes out as it did.
func TestStatement_emptyAccountIDRefused(t *testing.T) {
	var requests atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`[]`))
	})
	ctx := context.Background()
	from := time.Unix(1_700_000_000, 0)
	// Every shape of to: a window, a single second, the open end.
	for name, to := range map[string]time.Time{
		"window":      from.Add(time.Hour),
		"same second": from,
		"open end":    {},
	} {
		t.Run(name, func(t *testing.T) {
			for _, id := range pathidtest.Refused() {
				out, err := c.Transactions(ctx, id, from, to)
				require.ErrorIs(t, err, ErrEmptyID)
				assert.EqualError(t, err, "personal: empty identifier: accountID")
				assert.Nil(t, out)

				out, err = c.TransactionsRange(ctx, id, from, to)
				require.ErrorIs(t, err, ErrEmptyID)
				assert.EqualError(t, err, "personal: empty identifier: accountID")
				assert.Nil(t, out)

				var got []error
				for tx, err := range c.TransactionsRangeIter(ctx, id, from, to) {
					assert.Zero(t, tx)
					got = append(got, err)
				}
				require.Len(t, got, 1, "one error, then the sequence ends")
				assert.ErrorIs(t, got[0], ErrEmptyID)
				assert.EqualError(t, got[0], "personal: empty identifier: accountID")
			}
		})
	}
	assert.Zero(t, requests.Load(), "an empty account id must not be sent")
}

// The refusal comes before the range is looked at, so the caller learns
// about the id first; a valid id still gets the time-range error.
func TestStatement_emptyAccountIDBeforeRange(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("no request expected")
	})
	from := time.Unix(1_700_000_000, 0)
	to := from.Add(-time.Second)

	for _, id := range []string{"", " "} {
		_, err := c.TransactionsRange(context.Background(), id, from, to)
		require.ErrorIs(t, err, ErrEmptyID)
		assert.NotErrorIs(t, err, bank.ErrInvalidTimeRange)

		for _, err := range c.TransactionsRangeIter(context.Background(), id, from, to) {
			require.ErrorIs(t, err, ErrEmptyID)
			assert.NotErrorIs(t, err, bank.ErrInvalidTimeRange)
		}
	}

	_, err := c.TransactionsRange(context.Background(), "a", from, to)
	require.ErrorIs(t, err, bank.ErrInvalidTimeRange)
}

// An accepted id goes out as before, the default account "0" included.
func TestStatement_nonEmptyAccountIDSent(t *testing.T) {
	for id, segment := range pathidtest.Accepted() {
		wantPath := "/personal/statement/" + segment + "/1700000000/1700003600"
		var requests atomic.Int32
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			assert.Equal(t, wantPath, r.RequestURI)
			_, _ = w.Write([]byte(`[]`))
		})
		from := time.Unix(1_700_000_000, 0)

		_, err := c.Transactions(context.Background(), id, from, from.Add(time.Hour))
		require.NoError(t, err, id)

		_, err = c.TransactionsRange(context.Background(), id, from, from.Add(time.Hour))
		require.NoError(t, err, id)

		for _, err := range c.TransactionsRangeIter(context.Background(), id, from, from.Add(time.Hour)) {
			require.NoError(t, err, id)
		}
		assert.EqualValues(t, 3, requests.Load(), id)
	}
}

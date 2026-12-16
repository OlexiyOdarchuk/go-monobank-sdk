package corporate

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

func TestTransactionsRangeIter_streams(t *testing.T) {
	var hits atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		segs := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		from, _ := strconv.ParseInt(segs[3], 10, 64)
		body := `[` +
			`{"id":"` + segs[3] + `-a","time":` + strconv.FormatInt(from, 10) + `,"amount":1,"currencyCode":980}` +
			`]`
		_, _ = w.Write([]byte(body))
	})

	from := time.Unix(1_700_000_000, 0)
	to := from.Add(70 * 24 * time.Hour)

	var n int
	for tx, err := range c.TransactionsRangeIter(context.Background(), "rq-1", "acc", from, to) {
		require.NoError(t, err)
		assert.NotEmpty(t, tx.ID)
		n++
	}
	assert.Equal(t, 3, n)
	assert.Equal(t, int32(3), hits.Load())
}

// A zero to means "until now"; with from at the clock's now the range
// is that one second, and its rows are returned.
func TestTransactionsRangeIter_zeroToAtNowFetchesThatSecond(t *testing.T) {
	b := &statementBank{seconds: []int64{rangeT0 - 1, rangeT0}}
	c := newTestClient(t, b.handle(t))
	now := time.Unix(rangeT0, 0)
	c.now = func() time.Time { return now }
	var got bank.Transactions
	for tx, err := range c.TransactionsRangeIter(context.Background(), "rq", "0", now, time.Time{}) {
		require.NoError(t, err)
		got = append(got, tx)
	}
	assert.Equal(t, []string{"1700000000"}, ids(got))
}

func TestTransactionsRangeIter_toBeforeFromYieldsNothing(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("no request expected for an empty range")
	})
	now := time.Unix(rangeT0, 0)
	for _, err := range c.TransactionsRangeIter(context.Background(), "rq", "acc", now, now.Add(-time.Second)) {
		t.Fatal("expected zero yields, got", err)
	}
}

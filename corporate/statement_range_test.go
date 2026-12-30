package corporate

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// statementBank is a fake /personal/statement with one row at each of
// the given seconds. It answers from >= to with the 400 the corporate
// spec documents.
type statementBank struct {
	mu       sync.Mutex
	seconds  []int64
	requests []string
}

func (b *statementBank) handle(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		b.requests = append(b.requests, r.URL.Path)
		segs := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		require.Len(t, segs, 5, r.URL.Path)
		from, _ := strconv.ParseInt(segs[3], 10, 64)
		to, _ := strconv.ParseInt(segs[4], 10, 64)
		if to <= from {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errorDescription":"Value 'to' must be greater than 'from'"}`))

			return
		}
		var rows []string
		for _, s := range b.seconds {
			if s >= from && s <= to {
				id := strconv.FormatInt(s, 10)
				rows = append(rows, `{"id":"`+id+`","time":`+id+`,"amount":1,"currencyCode":980}`)
			}
		}
		_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
	}
}

func ids(txs bank.Transactions) []string {
	out := make([]string, 0, len(txs))
	for i := range txs {
		out = append(out, txs[i].ID)
	}

	return out
}

const (
	rangeT0     = int64(1_700_000_000)
	windowWidth = int64(bank.MaxStatementWindow / time.Second)
)

// C4: [from, from+31d+1s] used to end with /0/1702678401/1702678401,
// which the spec answers with 400.
func TestTransactionsRange_rangeOneSecondPastWindow(t *testing.T) {
	b := &statementBank{seconds: []int64{rangeT0, rangeT0 + windowWidth, rangeT0 + windowWidth + 1}}
	c := newTestClient(t, b.handle(t))

	from, to := time.Unix(rangeT0, 0), time.Unix(rangeT0+windowWidth+1, 0)
	got, err := c.TransactionsRange(context.Background(), "rq", "0", from, to)
	require.NoError(t, err)
	assert.Equal(t, []string{"1702678401", "1702678400", "1700000000"}, ids(got), "newest first")

	var iterated bank.Transactions
	for tx, err := range c.TransactionsRangeIter(context.Background(), "rq", "0", from, to) {
		require.NoError(t, err)
		iterated = append(iterated, tx)
	}
	assert.Equal(t, ids(got), ids(iterated))
}

// C4: a range shorter than a second used to be sent as
// /0/1700000000/1700000000; to == from used to return nothing although
// the API window is inclusive.
func TestTransactionsRange_singleSecond(t *testing.T) {
	b := &statementBank{seconds: []int64{rangeT0 - 1, rangeT0, rangeT0 + 1}}
	c := newTestClient(t, b.handle(t))

	for _, to := range []time.Time{time.Unix(rangeT0, 0), time.Unix(rangeT0, 500_000_000)} {
		got, err := c.TransactionsRange(context.Background(), "rq", "0", time.Unix(rangeT0, 0), to)
		require.NoError(t, err, to)
		assert.Equal(t, []string{"1700000000"}, ids(got), to)
	}
	assert.Equal(t, "/personal/statement/0/1699999999/1700000000", b.requests[0])
}

// #381: to before from is an error, also when to is the clock's now.
func TestTransactionsRange_toBeforeFrom(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("no request expected for a reversed range")
	})
	from := time.Unix(rangeT0, 0)
	c.now = func() time.Time { return from.Add(-time.Second) }
	for name, to := range map[string]time.Time{"to a second earlier": from.Add(-time.Second), "from after now": {}} {
		t.Run(name, func(t *testing.T) {
			out, err := c.TransactionsRange(context.Background(), "rq", "x", from, to)
			require.ErrorIs(t, err, bank.ErrInvalidTimeRange)
			assert.Nil(t, out)

			var errs []error
			for tx, err := range c.TransactionsRangeIter(context.Background(), "rq", "x", from, to) {
				assert.Zero(t, tx)
				errs = append(errs, err)
			}
			require.Len(t, errs, 1)
			assert.ErrorIs(t, errs[0], bank.ErrInvalidTimeRange)
		})
	}
}

// A to far ahead of the client's clock is cut to an hour after it.
func TestTransactionsRange_toInTheFuture(t *testing.T) {
	b := &statementBank{seconds: []int64{rangeT0 - 10, rangeT0}}
	c := newTestClient(t, b.handle(t))
	c.now = func() time.Time { return time.Unix(rangeT0, 0) }

	got, err := c.TransactionsRange(context.Background(), "rq", "0", time.Unix(rangeT0-100, 0), time.Unix(rangeT0+2*windowWidth, 0))
	require.NoError(t, err)
	assert.Equal(t, []string{"1700000000", "1699999990"}, ids(got))
	for _, err := range c.TransactionsRangeIter(context.Background(), "rq", "0", time.Unix(rangeT0-100, 0), time.Unix(rangeT0+2*windowWidth, 0)) {
		require.NoError(t, err)
	}
	path := "/personal/statement/0/1699999900/1700003600"
	assert.Equal(t, []string{path, path}, b.requests)
}

// C6: the iterator stored "now" into its captured to on the first
// range, so a later range over the same iter.Seq2 reused the old now
// and missed the newer transactions.
func TestTransactionsRangeIter_zeroToIsNowOnEveryRange(t *testing.T) {
	b := &statementBank{}
	c := newTestClient(t, b.handle(t))
	now := time.Unix(rangeT0, 0)
	c.now = func() time.Time { return now }

	seq := c.TransactionsRangeIter(context.Background(), "rq", "0", now.Add(-10_000*time.Second), time.Time{})
	for _, err := range seq {
		require.NoError(t, err)
	}
	now = now.Add(time.Hour)
	for _, err := range seq {
		require.NoError(t, err)
	}
	require.Len(t, b.requests, 2)
	assert.Equal(t, "/personal/statement/0/1699990000/1700000000", b.requests[0])
	assert.Equal(t, "/personal/statement/0/1699990000/1700003600", b.requests[1])
}

// A statement row with "time":null is read as a row without a time, which
// cannot be placed in the window: the range and the iterator stop with an
// error, where they would skip it or end early with rows unread.
func TestTransactionsRange_rowWithNullTimeIsAnError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"1","time":1700000100,"amount":1},{"id":"no-time","time":null,"amount":1}]`))
	})
	from, to := time.Unix(rangeT0, 0), time.Unix(rangeT0+3600, 0)

	got, err := c.TransactionsRange(context.Background(), "rq", "0", from, to)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "row 2 of 2")
	assert.NotContains(t, err.Error(), "no-time")
	assert.Empty(t, got)

	var iterErr error
	for _, err := range c.TransactionsRangeIter(context.Background(), "rq", "0", from, to) {
		if err != nil {
			iterErr = err
		}
	}
	require.Error(t, iterErr)
	assert.Contains(t, iterErr.Error(), "row 2 of 2")
}

func TestTransactionsRangeKeepsOutOfBoundsError(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = w.Write([]byte(`[{"id":"a","time":1703000000,"amount":1}]`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"Value field 'to' out of bounds"}`))
	})
	from := time.Unix(rangeT0, 0)
	rows, err := c.TransactionsRange(t.Context(), "rq", "0", from, from.Add(40*24*time.Hour))
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	assert.Equal(t, []string{"a"}, ids(rows))
	assert.EqualValues(t, 2, calls.Load())
}

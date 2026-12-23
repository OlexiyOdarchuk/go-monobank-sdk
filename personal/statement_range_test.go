package personal

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// statementBank is a fake /personal/statement with one row at each of
// the given seconds. Like the bank, it answers 400 when to is not
// greater than from.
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
		// Keep the newest 500 rows and return them oldest first.
		seconds := slices.Clone(b.seconds)
		slices.Sort(seconds)
		for _, s := range seconds {
			if s >= from && s <= to {
				id := strconv.FormatInt(s, 10)
				rows = append(rows, `{"id":"`+id+`","time":`+id+`,"amount":1,"currencyCode":980}`)
			}
		}
		if len(rows) > 500 {
			rows = rows[len(rows)-500:]
		}
		_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
	}
}

func ids(txs bank.Transactions) []string {
	out := make([]string, 0, len(txs))
	for i := range txs {
		out = append(out, txs[i].ID)
	}
	slices.Sort(out)

	return out
}

const (
	rangeT0     = int64(1_700_000_000)
	windowWidth = int64(bank.MaxStatementWindow / time.Second)
)

// P2: [from, from+31d+1s] used to end with /0/1702678401/1702678401,
// which the bank answers with 400.
func TestTransactionsRange_rangeOneSecondPastWindow(t *testing.T) {
	b := &statementBank{seconds: []int64{rangeT0, rangeT0 + windowWidth, rangeT0 + windowWidth + 1}}
	c := newTestClient(t, b.handle(t))

	from, to := time.Unix(rangeT0, 0), time.Unix(rangeT0+windowWidth+1, 0)
	got, err := c.TransactionsRange(context.Background(), "0", from, to)
	require.NoError(t, err)
	assert.Equal(t, []string{"1700000000", "1702678400", "1702678401"}, ids(got))

	var iterated bank.Transactions
	for tx, err := range c.TransactionsRangeIter(context.Background(), "0", from, to) {
		require.NoError(t, err)
		iterated = append(iterated, tx)
	}
	assert.Equal(t, ids(got), ids(iterated))
}

// P2: a range shorter than a second used to be sent as
// /0/1700000000/1700000000; to == from used to return nothing although
// the API window is inclusive.
func TestTransactionsRange_singleSecond(t *testing.T) {
	b := &statementBank{seconds: []int64{rangeT0 - 1, rangeT0, rangeT0 + 1}}
	c := newTestClient(t, b.handle(t))

	for _, to := range []time.Time{time.Unix(rangeT0, 0), time.Unix(rangeT0, 500_000_000)} {
		got, err := c.TransactionsRange(context.Background(), "0", time.Unix(rangeT0, 0), to)
		require.NoError(t, err, to)
		assert.Equal(t, []string{"1700000000"}, ids(got), to)
	}
	assert.Equal(t, "/personal/statement/0/1699999999/1700000000", b.requests[0])
}

func TestTransactionsRange_toBeforeFromFetchesNothing(t *testing.T) {
	c := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("no request expected for an empty range")
	})
	now := time.Unix(rangeT0, 0)
	out, err := c.TransactionsRange(context.Background(), "x", now, now.Add(-time.Second))
	require.NoError(t, err)
	assert.Nil(t, out)
}

// C6: the iterator stored "now" into its captured to on the first
// range, so a later range over the same iter.Seq2 reused the old now
// and missed the newer transactions.
func TestTransactionsRangeIter_zeroToIsNowOnEveryRange(t *testing.T) {
	b := &statementBank{}
	c := newTestClient(t, b.handle(t))
	now := time.Unix(rangeT0, 0)
	c.now = func() time.Time { return now }

	seq := c.TransactionsRangeIter(context.Background(), "0", now.Add(-10_000*time.Second), time.Time{})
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

func TestTransactionsRangeDrainsFullPersonalPage(t *testing.T) {
	b := &statementBank{}
	for i := range 501 {
		b.seconds = append(b.seconds, rangeT0+int64(i))
	}
	c := newTestClient(t, b.handle(t))
	txs, err := c.TransactionsRange(t.Context(), "0", time.Unix(rangeT0, 0), time.Unix(rangeT0+500, 0))
	require.NoError(t, err)
	require.Len(t, txs, 501)
	for i, tx := range txs {
		require.Equal(t, strconv.FormatInt(rangeT0+500-int64(i), 10), tx.ID)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	assert.Equal(t, []string{"/personal/statement/0/1700000000/1700000500", "/personal/statement/0/1700000000/1700000001"}, b.requests)
}

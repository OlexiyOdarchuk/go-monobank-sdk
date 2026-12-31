package business

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// fakeStatementBank answers /ext/v1/statement/{account}/{from}/{to}
// the way the spec describes it: the rows in [from, to], oldest first,
// at most limit of them (10 by default). Rows that share a second come
// in a random order on each request, because the spec does not fix it.
// newestFirst makes it return the newest rows first instead, as a
// server that ignores direction=DOWN would. The spec does not say whether
// the bounds are part of the window: excludesFrom and excludesTo make them
// not. noIDs leaves the id out of every row; the description names it.
type fakeStatementBank struct {
	t            *testing.T
	rows         []fakeRow // sorted by time
	newestFirst  bool
	excludesFrom bool
	excludesTo   bool
	noIDs        bool

	mu   sync.Mutex
	rng  *rand.Rand
	reqs [][3]int64 // from, to, limit
}

type fakeRow struct {
	id string
	ts int64
	// fields, when set, are the row's JSON members but time, and id is then
	// only its name in the test, sent as the description.
	fields string
}

func (b *fakeStatementBank) handler(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/ext/v1/statement/"), "/")
	if len(parts) != 3 {
		b.t.Errorf("unexpected path %q", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)

		return
	}
	from, _ := strconv.ParseInt(parts[1], 10, 64)
	to, _ := strconv.ParseInt(parts[2], 10, 64)
	limit := 10
	if l := r.URL.Query().Get("limit"); l != "" {
		limit, _ = strconv.Atoi(l)
	}
	// A bank that caps the page at the spec's maximum.
	limit = min(limit, StatementMaxLimit)
	if d := r.URL.Query().Get("direction"); d != string(StatementDown) {
		b.t.Errorf("direction = %q, want DOWN", d)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	b.reqs = append(b.reqs, [3]int64{from, to, int64(limit)})
	if to <= from {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"errorDescription":"Value 'to' must be greater than 'from'"}`))

		return
	}

	var in []fakeRow
	for _, row := range b.rows {
		if row.ts < from || row.ts > to ||
			b.excludesFrom && row.ts == from || b.excludesTo && row.ts == to {
			continue
		}
		in = append(in, row)
	}
	// Shuffle within each second, keeping the seconds in order.
	for i := 0; i < len(in); {
		j := i
		for j < len(in) && in[j].ts == in[i].ts {
			j++
		}
		b.rng.Shuffle(j-i, func(x, y int) { in[i+x], in[i+y] = in[i+y], in[i+x] })
		i = j
	}
	if b.newestFirst {
		slices.Reverse(in)
	}
	if len(in) > limit {
		in = in[:limit]
	}
	// Written by hand: a page of 500 rows through encoding/json and
	// map[string]any took most of the property test's time under -race.
	// The ids are plain ASCII, so a quoted string is valid JSON.
	out := make([]byte, 0, 64*len(in)+2)
	out = append(out, '[')
	for i, row := range in {
		if i > 0 {
			out = append(out, ',')
		}
		if row.fields != "" {
			out = fmt.Appendf(out, `{"description":%q,"time":%d,%s}`, row.id, row.ts, row.fields)

			continue
		}
		out = append(out, `{"description":`...)
		out = strconv.AppendQuote(out, row.id)
		if !b.noIDs {
			out = append(out, `,"id":`...)
			out = strconv.AppendQuote(out, row.id)
		}
		out = append(out, `,"time":`...)
		out = strconv.AppendInt(out, row.ts, 10)
		out = append(out, `,"amount":-100,"currencyCode":"980"}`...)
	}
	out = append(out, ']')
	_, _ = w.Write(out)
}

func (b *fakeStatementBank) client(t *testing.T) *Client {
	c, _ := newTestClient(t, b.handler)

	return c
}

// inProcessClient is a client that reaches the bank's handler without
// a socket. The property test makes hundreds of requests with pages of
// up to 500 rows, and under -race the HTTP server and the connections
// cost nearly as much as the decoding it is after.
func (b *fakeStatementBank) inProcessClient() *Client {
	hc := &http.Client{Transport: handlerTransport(b.handler)}

	return New("test-token", monobank.WithBaseURL("https://bank.test"), monobank.WithHTTPClient(hc))
}

// handlerTransport answers each request by calling the handler.
type handlerTransport http.HandlerFunc

func (h handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	http.HandlerFunc(h).ServeHTTP(rec, r)
	resp := rec.Result()
	resp.Request = r

	return resp, nil
}

func (b *fakeStatementBank) requests() [][3]int64 {
	b.mu.Lock()
	defer b.mu.Unlock()

	return slices.Clone(b.reqs)
}

// rowsAt builds n rows at second ts, named prefix-0, prefix-1, ...
func rowsAt(prefix string, ts int64, n int) []fakeRow {
	out := make([]fakeRow, n)
	for i := range out {
		out[i] = fakeRow{id: fmt.Sprintf("%s-%d", prefix, i), ts: ts}
	}

	return out
}

// spread builds n rows one second apart starting at ts.
func spread(prefix string, ts int64, n int) []fakeRow {
	out := make([]fakeRow, n)
	for i := range out {
		out[i] = fakeRow{id: fmt.Sprintf("%s-%d", prefix, i), ts: ts + int64(i)}
	}

	return out
}

func newFakeBank(t *testing.T, rows ...[]fakeRow) *fakeStatementBank {
	var all []fakeRow
	for _, r := range rows {
		all = append(all, r...)
	}
	slices.SortStableFunc(all, func(a, b fakeRow) int { return int(a.ts - b.ts) })
	return &fakeStatementBank{t: t, rows: all, rng: rand.New(rand.NewPCG(1, 2))}
}

type drained struct {
	ids  []string
	errs []error
}

// drain ranges over the iterator to the end, going on after errors
// unless stopOnErr is set.
func drain(seq func(func(StatementItem, error) bool), stopOnErr bool) drained {
	var d drained
	for op, err := range seq {
		if err != nil {
			d.errs = append(d.errs, err)
			if stopOnErr {
				break
			}

			continue
		}
		d.ids = append(d.ids, op.Description)
	}

	return d
}

func ids(rows []fakeRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.id
	}

	return out
}

const t0 = int64(1_700_000_000)

// B1: with the spec's oldest-first order and one row per page, the old
// iterator assumed newest first on every page and yielded 1 of 25.
func TestStatementAll_oldestFirst_pageSizeOne(t *testing.T) {
	bank := newFakeBank(t, spread("op", t0+10, 25))
	c := bank.client(t)

	got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+100, 0), 1), true)

	require.Empty(t, got.errs)
	assert.Equal(t, ids(bank.rows), got.ids, "every row once, oldest first")
}

// B1: 12 rows in the first second of the window, then 13 more. The
// old iterator yielded 10 of 25.
func TestStatementAll_burstAtStart(t *testing.T) {
	for _, pageSize := range []int{0, 10} {
		t.Run(strconv.Itoa(pageSize), func(t *testing.T) {
			bank := newFakeBank(t, rowsAt("burst", t0, 12), spread("op", t0+1, 13))
			c := bank.client(t)

			got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+100, 0), pageSize), true)

			require.Empty(t, got.errs)
			assert.ElementsMatch(t, ids(bank.rows), got.ids)
			assert.Len(t, got.ids, 25, "no row twice")
		})
	}
}

// B2: a second with more rows than a page, at the end of the window,
// is read in full with one larger page instead of being skipped.
func TestStatementAll_burstAtEnd(t *testing.T) {
	bank := newFakeBank(t, spread("op", t0, 13), rowsAt("burst", t0+100, 12))
	c := bank.client(t)

	got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+100, 0), 10), true)

	require.Empty(t, got.errs)
	assert.ElementsMatch(t, ids(bank.rows), got.ids)
	assert.Len(t, got.ids, 25)
}

// B2: a burst in the middle of the window, at a second the page edge
// cuts through.
func TestStatementAll_burstInMiddle(t *testing.T) {
	bank := newFakeBank(t, spread("a", t0, 7), rowsAt("burst", t0+50, 12), spread("b", t0+60, 6))
	c := bank.client(t)

	got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+100, 0), 10), true)

	require.Empty(t, got.errs)
	assert.ElementsMatch(t, ids(bank.rows), got.ids)
	assert.Len(t, got.ids, 25)
}

// B2: a second that holds more rows than the API can page through is
// reported, not skipped: the old iterator stepped past it and returned
// no error. A loop that goes on after the error gets the rest of the
// window.
func TestStatementAll_overflowIsReported(t *testing.T) {
	over := rowsAt("burst", t0+5, StatementMaxLimit+1)
	bank := newFakeBank(t, spread("a", t0, 3), over, spread("b", t0+6, 4))
	c := bank.client(t)

	got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+100, 0), 10), false)

	require.Len(t, got.errs, 1)
	assert.ErrorIs(t, got.errs[0], ErrStatementOverflow)
	var oe *StatementOverflowError
	require.ErrorAs(t, got.errs[0], &oe)
	assert.Equal(t, t0+5, oe.Second.Unix())
	assert.Len(t, got.ids, 3+StatementMaxLimit+4, "every row but the one past the cap")
	assert.Subset(t, got.ids, append(ids(spread("a", t0, 3)), ids(spread("b", t0+6, 4))...))
}

// A loop that stops on the overflow error makes no more requests.
func TestStatementAll_overflowStops(t *testing.T) {
	bank := newFakeBank(t, rowsAt("burst", t0+5, StatementMaxLimit), spread("b", t0+6, 4))
	c := bank.client(t)

	got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+100, 0), StatementMaxLimit), true)

	require.Len(t, got.errs, 1)
	assert.ErrorIs(t, got.errs[0], ErrStatementOverflow)
	assert.Len(t, got.ids, StatementMaxLimit)
	for _, req := range bank.requests() {
		assert.LessOrEqual(t, req[0], t0, "nothing after the second is asked for")
	}
}

// B1: a server that answers newest first (ignoring direction=DOWN) is
// reported instead of being paged by a guess.
func TestStatementAll_newestFirstIsAnError(t *testing.T) {
	for _, pageSize := range []int{1, 10} {
		t.Run(strconv.Itoa(pageSize), func(t *testing.T) {
			bank := newFakeBank(t, spread("op", t0, 25))
			bank.newestFirst = true
			c := bank.client(t)

			got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+100, 0), pageSize), false)

			require.Len(t, got.errs, 1)
			assert.ErrorIs(t, got.errs[0], ErrStatementOrder)
			assert.Empty(t, got.ids, "rows of a page in the wrong order are not yielded")
		})
	}
}

// B8: bounds with sub-second parts. A window inside one second used to
// be sent as from == to, which the bank refuses with 400; a page that
// ends at the last second of the window led to the same request.
func TestStatementAll_subSecondBounds(t *testing.T) {
	t.Run("window inside one second", func(t *testing.T) {
		bank := newFakeBank(t, rowsAt("op", t0, 3), rowsAt("next", t0+1, 2))
		c := bank.client(t)

		from := time.Unix(t0, 300_000_000)
		to := time.Unix(t0, 700_000_000)
		got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", from, to, 0), true)

		require.Empty(t, got.errs)
		assert.ElementsMatch(t, ids(rowsAt("op", t0, 3)), got.ids, "the second's rows, not the next second's")
	})
	t.Run("page ends at the last second", func(t *testing.T) {
		bank := newFakeBank(t, spread("op", t0, 5))
		c := bank.client(t)

		to := time.Unix(t0+4, 900_000_000)
		got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), to, 5), true)

		require.Empty(t, got.errs)
		assert.Equal(t, ids(bank.rows), got.ids)
	})
	t.Run("from equals to", func(t *testing.T) {
		bank := newFakeBank(t, rowsAt("op", t0, 2))
		c := bank.client(t)

		got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0, 0), 0), true)

		require.Empty(t, got.errs)
		assert.ElementsMatch(t, ids(bank.rows), got.ids)
	})
}

// A pageSize above the spec's maximum is capped: a bank that answers
// with at most 500 rows would otherwise look like it had sent the last
// page, and the iterator stopped early without an error.
func TestStatementAll_pageSizeAboveMaximum(t *testing.T) {
	bank := newFakeBank(t, spread("op", t0, 700))
	c := bank.client(t)

	got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+1000, 0), 1000), true)

	require.Empty(t, got.errs)
	assert.Equal(t, ids(bank.rows), got.ids)
	for _, req := range bank.requests() {
		assert.LessOrEqual(t, req[2], int64(StatementMaxLimit), "limit sent")
	}
}

// A window is asked for with the second after it, so a second with no
// rows in the window can come back with a full page of rows from the
// second after it. Those rows are outside the window: no row and no
// overflow for a second the caller did not ask about. It is a named test
// because TestStatementAll_property does not draw this case: its cases
// come from one fixed seed, and none of them has such a window.
func TestStatementAll_emptyOneSecondWindowBeforeFullPage(t *testing.T) {
	// A second more than a page holds is the same case: the page the bank
	// returns is full either way.
	for _, next := range []int{StatementMaxLimit, StatementMaxLimit + 1} {
		// 0 and 10 reach the iterator's retry with the largest page; the
		// largest page itself goes straight to the check.
		for _, pageSize := range []int{0, 10, StatementMaxLimit} {
			t.Run(fmt.Sprintf("next second %d rows, page %d", next, pageSize), func(t *testing.T) {
				bank := newFakeBank(t, rowsAt("next", t0+1, next))
				c := bank.inProcessClient()

				got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001",
					time.Unix(t0, 0), time.Unix(t0, 0), pageSize), false)

				assert.Empty(t, got.errs, "no overflow for a second outside the window")
				assert.Empty(t, got.ids, "rows of the second after the window")
				reqs := bank.requests()
				require.NotEmpty(t, reqs, "the bank was asked")
				for _, req := range reqs {
					assert.GreaterOrEqual(t, req[0], t0-1)
					assert.LessOrEqual(t, req[1], t0+1)
				}
			})
		}
	}
}

func TestStatement_sameSecondBoundsRefused(t *testing.T) {
	c, _ := newTestClient(t, func(http.ResponseWriter, *http.Request) {
		t.Error("no request expected")
	})
	_, err := c.Statement(context.Background(), "UA293220010000026000000000001",
		time.Unix(t0, 100_000_000), time.Unix(t0, 900_000_000), StatementDown, 0)
	assert.ErrorIs(t, err, ErrInvalidTimeRange)
}

func TestStatementAll_zeroFrom(t *testing.T) {
	bank := newFakeBank(t)
	c := bank.client(t)

	got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Time{}, time.Unix(t0, 0), 0), true)

	require.Len(t, got.errs, 1)
	assert.ErrorIs(t, got.errs[0], ErrInvalidTimeRange)
	assert.Empty(t, bank.requests())
}

// propertyCases is how many random statements the property test draws.
const propertyCases = 60

// skipPropertyCase reports whether case n is left out of this run. Pages
// near StatementMaxLimit hold about 500 rows each, and decoding them
// under the race detector makes the full set the slowest test of the
// package, so with -short or -race every third case runs (2, 5, 8, ...).
// The cases come from one seed in a fixed order, and the ones left out are
// still drawn, so the ones that run are the same as in a full run. Every
// third case, not the first 20: those never draw a window of one second,
// a page of 500 rows with a large second, or rows past the end of the
// window.
func skipPropertyCase(n int) bool {
	return (testing.Short() || raceEnabled) && n%3 != 2
}

// TestStatementAll_property runs random statements against the fake
// bank (60, or every third one with -short or -race): bursts, seconds
// with more rows than any page, every page size, and a bank that leaves
// out either bound, both or none. Each row of the
// window must come out exactly once, except rows of a second with
// StatementMaxLimit rows or more, for which the iterator must report an
// overflow. No request may have from >= to.
//
// The same statements then go through a bank that answers newest first.
// The iterator may refuse its pages, but what it gives without an
// ErrStatementOrder must be complete by the same rules.
func TestStatementAll_property(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 11))
	pageSizes := []int{0, 1, 2, 3, 10, 100, StatementMaxLimit}
	for n := range propertyCases {
		rows, last := randomStatement(rng)
		from := t0 + int64(rng.IntN(5))
		to := last - int64(rng.IntN(5))
		pageSize := pageSizes[rng.IntN(len(pageSizes))]
		if skipPropertyCase(n) {
			continue
		}

		for v := range 8 {
			// Two of the variants of a case with -short or -race.
			if (testing.Short() || raceEnabled) && v%4 != n/3%4 {
				continue
			}
			name := fmt.Sprintf("case %d (page %d, variant %d)", n, pageSize, v)
			bank := newFakeBank(t, rows)
			bank.rng = rand.New(rand.NewPCG(uint64(n), 3))
			bank.excludesFrom, bank.excludesTo, bank.newestFirst = v&1 != 0, v&2 != 0, v&4 != 0
			bank.noIDs = n%2 == 0
			c := bank.inProcessClient()

			got := drain(c.StatementAll(context.Background(), "UA293220010000026000000000001",
				time.Unix(from, 0), time.Unix(to, 999_000_000), pageSize), false)
			if to < from {
				require.Len(t, got.errs, 1, name)
				require.ErrorIs(t, got.errs[0], ErrInvalidTimeRange, name)
				require.Empty(t, bank.requests(), name)

				continue
			}
			if bank.newestFirst && slices.ContainsFunc(got.errs,
				func(err error) bool { return errors.Is(err, ErrStatementOrder) }) {
				continue
			}
			checkDrained(t, name, bank, from, to, got)
		}
	}
}

// randomStatement builds rows over a few dozen seconds: mostly a few
// per second, some bursts, and some seconds around StatementMaxLimit.
// last is the second of the last row.
func randomStatement(rng *rand.Rand) (rows []fakeRow, last int64) {
	last = t0
	for i := range rng.IntN(40) {
		last += int64(rng.IntN(3))
		count := 1 + rng.IntN(4)
		switch rng.IntN(25) {
		case 0:
			count = 10 + rng.IntN(30)
		case 1:
			count = StatementMaxLimit - 1 + rng.IntN(3)
		}
		rows = append(rows, rowsAt(fmt.Sprintf("s%d", i), last, count)...)
	}

	return rows, last
}

// checkDrained checks what StatementAll yielded for [from, to] against
// the bank's rows.
func checkDrained(t *testing.T, name string, bank *fakeStatementBank, from, to int64, got drained) {
	t.Helper()
	perSecond := map[int64]int{}
	timeOf := map[string]int64{}
	for _, r := range bank.rows {
		timeOf[r.id] = r.ts
		if r.ts >= from && r.ts <= to {
			perSecond[r.ts]++
		}
	}
	overflowing := map[int64]bool{}
	for s, k := range perSecond {
		if k >= StatementMaxLimit {
			overflowing[s] = true
		}
	}
	reported := map[int64]bool{}
	for _, err := range got.errs {
		var oe *StatementOverflowError
		require.ErrorAs(t, err, &oe, "%s: unexpected error", name)
		reported[oe.Second.Unix()] = true
	}
	assert.Equal(t, overflowing, reported, "%s: overflow reported for exactly the full seconds", name)

	// No testify in the loops: with -race it took most of the time.
	seen := map[string]bool{}
	for i, id := range got.ids {
		if seen[id] {
			t.Fatalf("%s: %s twice", name, id)
		}
		seen[id] = true
		if i > 0 && timeOf[got.ids[i-1]] > timeOf[id] {
			t.Fatalf("%s: %s is not oldest first", name, id)
		}
	}
	for _, r := range bank.rows {
		inWindow := r.ts >= from && r.ts <= to
		switch {
		case !inWindow && seen[r.id]:
			t.Errorf("%s: %s outside the window", name, r.id)
		case inWindow && !overflowing[r.ts] && !seen[r.id]:
			t.Errorf("%s: %s missing", name, r.id)
		}
	}
	for _, req := range bank.requests() {
		if req[0] >= req[1] {
			t.Fatalf("%s: request with from >= to: %d, %d", name, req[0], req[1])
		}
	}
}

func TestStatementOverflowError_message(t *testing.T) {
	err := &StatementOverflowError{Second: time.Unix(t0, 0)}
	assert.Contains(t, err.Error(), "1700000000")
	assert.True(t, errors.Is(err, ErrStatementOverflow))
	assert.False(t, errors.Is(err, ErrStatementOrder))
}

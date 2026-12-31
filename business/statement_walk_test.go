package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The spec says "from which" and "to which" operations are returned, not
// whether the bounds are included. Rows at both edges and at every page
// border must come either way, for every page size, order within a second
// and with or without ids.
func TestStatementAll_bounds(t *testing.T) {
	if testing.Short() {
		t.Skip("compares a table, one call after another")
	}
	layouts := map[string][]fakeRow{
		"spread": spread("op", t0-2, 14),
		"pairs": slices.Concat(rowsAt("p", t0-1, 4), rowsAt("q", t0, 2), rowsAt("r", t0+1, 3),
			rowsAt("s", t0+4, 2), rowsAt("u", t0+9, 3), rowsAt("v", t0+10, 5), rowsAt("w", t0+11, 5)),
		// More rows than a page of 500 in the seconds around the window.
		"crowded around": slices.Concat(rowsAt("p", t0-1, 501), spread("op", t0, 11), rowsAt("w", t0+11, 501)),
		"crowded before": slices.Concat(rowsAt("p", t0-1, 499), rowsAt("q", t0, 7), rowsAt("r", t0+10, 1)),
		"empty":          slices.Concat(rowsAt("p", t0-1, 500), rowsAt("w", t0+11, 500)),
	}
	for name, rows := range layouts {
		for v := range 8 {
			for _, pageSize := range []int{0, 1, 2, 3, StatementMaxLimit} {
				for _, to := range []int64{t0, t0 + 1, t0 + 10} {
					bank := newFakeBank(t, rows)
					bank.excludesFrom, bank.excludesTo, bank.noIDs = v&1 != 0, v&2 != 0, v&4 != 0
					got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001",
						time.Unix(t0, 0), time.Unix(to, 0), pageSize), true)
					checkDrained(t, fmt.Sprintf("%s, variant %d, page %d, to +%d", name, v, pageSize, to-t0),
						bank, t0, to, got)
				}
			}
		}
	}
}

// pageSize 0 asks for the largest page, not for the bank's default of 10.
func TestStatementAll_pageSizeZeroIsTheMaximum(t *testing.T) {
	for _, pageSize := range []int{0, -1} {
		bank := newFakeBank(t, spread("op", t0, 120))
		got := drain(bank.client(t).StatementAll(context.Background(), "UA293220010000026000000000001",
			time.Unix(t0, 0), time.Unix(t0+200, 0), pageSize), true)
		require.Empty(t, got.errs)
		assert.Equal(t, ids(bank.rows), got.ids)
		require.Len(t, bank.requests(), 1)
		assert.Equal(t, int64(StatementMaxLimit), bank.requests()[0][2])
	}
}

// Without to the window ends now, and no second of the future is asked for,
// except when the window is a single second: the bank wants to above from.
func TestStatementAll_zeroToAsksForNoFuture(t *testing.T) {
	bank := newFakeBank(t)
	before := time.Now().Unix()
	got := drain(bank.client(t).StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(before-100, 0), time.Time{}, 0), true)
	require.Empty(t, got.errs)
	require.Len(t, bank.requests(), 1)
	assert.Equal(t, before-101, bank.requests()[0][0])
	assert.GreaterOrEqual(t, bank.requests()[0][1], before)
	assert.LessOrEqual(t, bank.requests()[0][1], time.Now().Unix())

	bank = newFakeBank(t)
	from := time.Now()
	got = drain(bank.client(t).StatementAll(context.Background(), "UA293220010000026000000000001", from, time.Time{}, 0), true)
	require.Empty(t, got.errs)
	require.Len(t, bank.requests(), 1)
	assert.Greater(t, bank.requests()[0][1], from.Unix())
}

// With to given, the second after it is asked for on every page.
func TestStatementAll_givenToAsksForASecondMore(t *testing.T) {
	bank := newFakeBank(t, spread("op", t0, 5))
	got := drain(bank.client(t).StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+10, 0), 3), true)
	checkDrained(t, "given to", bank, t0, t0+10, got)
	require.Greater(t, len(bank.requests()), 1)
	for _, req := range bank.requests() {
		assert.Equal(t, t0+11, req[1])
	}
}

// The end of an open window, on a bank whose rows go up to now: a page cut
// in the last second is continued.
func TestStatementWalk_openEnd(t *testing.T) {
	for v := range 4 {
		for _, pageSize := range []int{1, 2, 3, 500} {
			bank := newFakeBank(t, spread("a", t0, 5), rowsAt("last", t0+5, 4))
			bank.excludesFrom = v&1 != 0
			// A bank that leaves out the upper bound may leave out that second.
			bank.excludesTo = v&2 != 0
			c := bank.inProcessClient()
			w := statementWalk{
				fetch: func(lo, hi int64, limit int) (*statementPage, error) {
					return c.statementPage(t.Context(), "UA293220010000026000000000001", time.Unix(lo, 0), time.Unix(hi, 0), StatementDown, limit)
				},
				pageSize: pageSize, lo: t0, hi: t0 + 5, openEnd: true,
			}
			got := drain(w.run, true)
			require.Empty(t, got.errs)
			want := ids(bank.rows)
			if bank.excludesTo {
				want = want[:5]
			}
			assert.ElementsMatch(t, want, got.ids, "variant %d, page %d", v, pageSize)
			for _, req := range bank.requests() {
				if req[1] > t0+5 {
					assert.GreaterOrEqual(t, req[0], t0+4, "only for the last second")
				}
			}
		}
	}
}

// pagesFrom answers every statement request from rows (JSON objects with
// their second), oldest first, bounds included, cut to the limit. The rows
// of one second come in the opposite order from the second request on.
func pagesFrom(t *testing.T, rows []timedRow) *Client {
	rows = slices.Clone(rows)
	calls := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 2 {
			slices.Reverse(rows)
			slices.SortStableFunc(rows, func(a, b timedRow) int { return int(a.ts - b.ts) })
		}
		var from, to int64
		var limit int
		_, err := fmt.Sscanf(strings.TrimPrefix(r.URL.Path, "/ext/v1/statement/"+testSenderIBAN+"/"), "%d/%d", &from, &to)
		assert.NoError(t, err)
		_, err = fmt.Sscanf(r.URL.Query().Get("limit"), "%d", &limit)
		assert.NoError(t, err)
		var out []string
		for _, row := range rows {
			if row.ts >= from && row.ts <= to && len(out) < limit {
				own := fmt.Sprintf(`"time":%d,`, row.ts)
				if strings.Contains(row.fields, `"time":`) {
					own = ""
				}
				out = append(out, "{"+own+row.fields+"}")
			}
		}
		_, _ = fmt.Fprintf(w, "[%s]", strings.Join(out, ","))
	})

	return c
}

type timedRow struct {
	ts     int64
	fields string
}

// The spec has a "reverse" flag and does not say that a reversal has an id
// of its own, so an id can come twice, also within the second where a page
// is cut.
func TestStatementAll_sameIDTwice(t *testing.T) {
	const paid, reversed = `"id":"X","amount":-100`, `"id":"X","amount":100,"reverse":true`
	const flagged = `"id":"X","amount":-100,"reverse":true`
	want := map[string][]string{
		"later second":    {"W1 false", "X-100 false", "X100 true", "Y1 false"},
		"at the cut":      {"W1 false", "X-100 false", "X100 true", "Y1 false"},
		"only the flag":   {"W1 false", "X-100 false", "X-100 true", "Y1 false"},
		"the same, later": {"W1 false", "X-100 false", "X-100 false", "Y1 false"},
		"only the amount": {"W1 false", "X-100 false", "X100 false", "Y1 false"},
	}
	for name, rows := range map[string][]timedRow{
		"later second":    {{t0, `"id":"W","amount":1`}, {t0 + 2, paid}, {t0 + 3, reversed}, {t0 + 4, `"id":"Y","amount":1`}},
		"the same, later": {{t0, `"id":"W","amount":1`}, {t0 + 2, paid}, {t0 + 3, paid}, {t0 + 4, `"id":"Y","amount":1`}},
		"only the flag":   {{t0, `"id":"W","amount":1`}, {t0 + 2, paid}, {t0 + 2, flagged}, {t0 + 4, `"id":"Y","amount":1`}},
		"only the amount": {{t0, `"id":"W","amount":1`}, {t0 + 2, paid}, {t0 + 2, `"id":"X","amount":100`}, {t0 + 4, `"id":"Y","amount":1`}},
		"at the cut":      {{t0, `"id":"W","amount":1`}, {t0 + 2, paid}, {t0 + 2, reversed}, {t0 + 4, `"id":"Y","amount":1`}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for op, err := range pagesFrom(t, rows).StatementAll(context.Background(), "UA293220010000026000000000001",
				time.Unix(t0, 0), time.Unix(t0+9, 0), 2) {
				require.NoError(t, err)
				got = append(got, fmt.Sprintf("%s%d %t", op.ID, op.Amount.Minor, op.Reverse))
			}
			assert.Equal(t, want[name], got)
		})
	}
}

// Random statements whose seconds hold rows with the same id, with an empty
// or blank one, and rows that are the same to the letter. Each row must come
// as many times as the bank has it, wherever a page is cut. The fake bank
// shuffles the rows of a second on each request.
func TestStatementAll_propertyRepeatedIDs(t *testing.T) {
	rng := rand.New(rand.NewPCG(13, 17))
	wireIDs := []string{`"id":"X"`, `"id":"Y"`, `"id":""`, `"id":"  "`, `"id":null`, `"currencyCode":"980"`}
	cut := 0 // cases with a page cut inside a second
	for n := range 400 {
		var rows []fakeRow
		for s := range int64(1 + rng.IntN(6)) {
			for range rng.IntN(6) {
				id, amount := rng.IntN(len(wireIDs)), 1-2*rng.IntN(2)
				rows = append(rows, fakeRow{
					id: fmt.Sprintf("%d/%d/%d", s, id, amount), ts: t0 + s,
					fields: fmt.Sprintf(`%s,"amount":%d,"reverse":%t`, wireIDs[id], amount, amount > 0),
				})
			}
		}
		pageSize := 2 + rng.IntN(6)
		if pageSize < len(rows) && rows[pageSize-1].ts == rows[pageSize].ts {
			cut++
		}
		bank := newFakeBank(t, rows)
		bank.rng = rand.New(rand.NewPCG(uint64(n), 5))
		bank.excludesFrom, bank.excludesTo = n&1 != 0, n&2 != 0
		got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001",
			time.Unix(t0, 0), time.Unix(t0+9, 0), pageSize), false)
		require.Empty(t, got.errs, "case %d", n)
		want := ids(rows)
		slices.Sort(want)
		slices.Sort(got.ids)
		require.Equal(t, want, append([]string{}, got.ids...), "case %d, page %d", n, pageSize)
	}
	assert.Greater(t, cut, 100, "the cases do cut a second")
}

// A row can disappear between two requests. That must not hide the same id
// at a later second.
func TestStatementAll_rowGoneAtTheCut(t *testing.T) {
	calls := 0
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			_, _ = fmt.Fprintf(w, `[{"id":"W","time":%d,"amount":1},{"id":"X","time":%d,"amount":1}]`, t0, t0+2)

			return
		}
		_, _ = fmt.Fprintf(w, `[{"id":"X","time":%d,"amount":1}]`, t0+3)
	})
	n := 0
	for _, err := range c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+9, 0), 2) {
		require.NoError(t, err)
		n++
	}
	assert.Equal(t, 3, n)
}

// Rows without an id at the second where a page is cut: each is given as
// many times as the bank has it, also when two are the same to the letter.
func TestStatementAll_rowsWithoutIDAtTheCut(t *testing.T) {
	for _, id := range []string{``, `"id":"",`, `"id":"  ",`, `"id":null,`} {
		rows := []timedRow{{t0, id + `"amount":1`}}
		for _, name := range []string{"b", "b", "c", "b", "d"} {
			rows = append(rows, timedRow{t0 + 1, fmt.Sprintf(`%s"amount":1,"ultimateDebit":{"name":%q}`, id, name)})
		}
		var names []string
		for op, err := range pagesFrom(t, rows).StatementAll(context.Background(), "UA293220010000026000000000001",
			time.Unix(t0, 0), time.Unix(t0+9, 0), 3) {
			require.NoError(t, err)
			if op.UltimateDebit != nil {
				names = append(names, op.UltimateDebit.Name)
			}
		}
		slices.Sort(names)
		assert.Equal(t, []string{"b", "b", "b", "c", "d"}, names, id)
	}
}

// A row that cannot be placed in the period is an error, and none of its
// page is given: the iterator pages by time.
func TestStatementAll_rowThatCannotBePlaced(t *testing.T) {
	good := fmt.Sprintf(`{"id":"g","description":"g","time":%d,"amount":1}`, t0+5)
	at := func(ts int64) string { return fmt.Sprintf(`{"id":"MARK","time":%d,"amount":1}`, ts) }
	for _, tc := range []struct {
		name, body string
		want       error
		text       string
	}{
		{"no time, first", `[{"id":"MARK","amount":1},` + good + `]`, monobank.ErrEmptyResponse, "time in row 1"},
		{"no time, last", `[` + good + `,{"id":"MARK","amount":1}]`, monobank.ErrEmptyResponse, "time in row 2"},
		{"null time", `[` + good + `,{"id":"MARK","time":null,"amount":1}]`, monobank.ErrEmptyResponse, "time in row 2"},
		{"no amount", `[` + good + `,{"id":"MARK","time":1}]`, monobank.ErrEmptyResponse, "amount in row 2"},
		{"before", `[` + at(t0-2) + `,` + good + `]`, ErrStatementOrder, "outside the period"},
		{"after", `[` + good + `,` + at(t0+12) + `]`, ErrStatementOrder, "outside the period"},
		{"epoch", `[` + at(0) + `]`, ErrStatementOrder, "outside the period"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := drain(clientAnswering(t, tc.body).StatementAll(context.Background(), "UA293220010000026000000000001",
				time.Unix(t0, 0), time.Unix(t0+10, 0), 0), false)
			require.Len(t, got.errs, 1)
			require.ErrorIs(t, got.errs[0], tc.want)
			assert.Contains(t, got.errs[0].Error(), tc.text)
			assert.NotContains(t, got.errs[0].Error(), "MARK")
			row, only := errors.AsType[*monobank.RowError](got.errs[0])
			if tc.want == ErrStatementOrder {
				assert.False(t, only)
				assert.Empty(t, got.ids)

				return
			}
			assert.True(t, only)
			assert.Contains(t, tc.text, fmt.Sprintf("row %d", row.Index+1))
			assert.Equal(t, []string{"g"}, got.ids, "the walk goes on")
		})
	}
}

// Once a page shows that the bank includes from, the exact bound goes out,
// and a crowded second before it cannot fill the page again.
func TestStatementAll_learnsThatFromIsIncluded(t *testing.T) {
	bank := newFakeBank(t, rowsAt("before", t0-1, 3), spread("op", t0, 8))
	got := drain(bank.client(t).StatementAll(context.Background(), "UA293220010000026000000000001",
		time.Unix(t0, 0), time.Unix(t0+20, 0), 3), true)
	require.Empty(t, got.errs)
	assert.Equal(t, ids(spread("op", t0, 8)), got.ids)
	reqs := bank.requests()
	assert.Equal(t, t0-1, reqs[0][0])
	for _, req := range reqs[1:] {
		assert.GreaterOrEqual(t, req[0], t0)
	}
	assert.Len(t, reqs, 5, "one page of the second before, then 3, 2, 2 and 2 new rows")
}

// The second before 0 cannot be asked for.
func TestStatementAll_fromTheEpoch(t *testing.T) {
	bank := newFakeBank(t, rowsAt("op", 0, 2), rowsAt("next", 1, 2))
	for _, to := range []int64{0, 5} {
		got := drain(bank.client(t).StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(0, 0), time.Unix(to, 0), 0), true)
		checkDrained(t, "epoch", bank, 0, to, got)
	}
}

func TestStatementAll_crowdedSecondAfterTheEpoch(t *testing.T) {
	bank := newFakeBank(t, rowsAt("burst", 1, StatementMaxLimit))
	got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(0, 0), time.Unix(5, 0), 0), false)
	checkDrained(t, "epoch", bank, 0, 5, got)
}

// The extra requests are made only when they are needed.
func TestStatementAll_requestsAroundACrowdedSecond(t *testing.T) {
	burst := rowsAt("burst", t0+5, StatementMaxLimit)
	for _, tc := range []struct {
		name     string
		rows     []fakeRow
		from     int64
		pageSize int
		limits   []int64
	}{
		// After the burst the walk asks from the burst's second, since it does
		// not know yet that the bound is included. The burst fills that page
		// too, and the last request leaves it out: 3 in all.
		// Without a known order there are two more, for rows that a bank
		// answering newest first would hide.
		{"order not seen", burst, t0, 0, []int64{500, 500, 500, 500, 500}},
		{"order seen", slices.Concat(spread("a", t0, 3), burst), t0, 0, []int64{500, 500, 500, 500}},
		{"order seen, two bursts", slices.Concat(spread("a", t0, 3), burst, rowsAt("next", t0+9, StatementMaxLimit)),
			t0, 0, []int64{500, 500, 500, 500, 500}},
		{"starts the window", burst, t0 + 5, 0, []int64{500, 500, 500}},
		// A burst takes one largest page; the next page is of pageSize again.
		{"page size comes back", slices.Concat(rowsAt("p", t0, 12), spread("b", t0+1, 3)), t0, 10, []int64{10, 500}},
		{"page size comes back after a full page", slices.Concat(rowsAt("p", t0, 12), spread("b", t0+1, 488), spread("c", t0+600, 5)),
			t0, 10, []int64{10, 500, 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bank := newFakeBank(t, tc.rows)
			got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001",
				time.Unix(tc.from, 0), time.Unix(t0+1000, 0), tc.pageSize), false)
			checkDrained(t, tc.name, bank, tc.from, t0+1000, got)
			var limits []int64
			for _, req := range bank.requests() {
				limits = append(limits, req[2])
			}
			assert.Equal(t, tc.limits, limits)
		})
	}
}

// A page of the largest size within one second does not show the order. A
// bank that answers newest first would then hide everything older.
func TestStatementAll_crowdedSecondNewestFirst(t *testing.T) {
	for _, tc := range []struct {
		name    string
		crowded int64
	}{{"inside the window", t0 + 5}, {"the second after the window", t0 + 11}} {
		for v := range 4 {
			for _, older := range []int64{t0, t0 + 4} {
				bank := newFakeBank(t, rowsAt("old", older, 2), rowsAt("burst", tc.crowded, StatementMaxLimit))
				bank.newestFirst, bank.excludesFrom, bank.excludesTo = true, v&1 != 0, v&2 != 0
				if bank.excludesTo && tc.crowded == t0+11 {
					continue // the second after the window never comes
				}
				got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001",
					time.Unix(t0, 0), time.Unix(t0+10, 0), 0), false)
				assert.True(t, slices.ContainsFunc(got.errs, func(err error) bool {
					return errors.Is(err, ErrStatementOrder)
				}), "%s, variant %d, older +%d: %v", tc.name, v, older-t0, got.errs)
			}
		}
	}
}

// A loop that breaks at any point makes no request after it, and the
// iterator can be ranged over again from the start.
func TestStatementAll_breakAnywhere(t *testing.T) {
	bank := newFakeBank(t, rowsAt("a", t0, 3), spread("b", t0+1, 6))
	bank.rng = rand.New(rand.NewPCG(5, 6))
	seq := bank.client(t).StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+20, 0), 4)
	for stop := 1; stop <= len(bank.rows); stop++ {
		n, before := 0, 0
		for _, err := range seq {
			require.NoError(t, err)
			if n++; n == stop {
				before = len(bank.requests())

				break
			}
		}
		assert.Equal(t, stop, n)
		assert.Len(t, bank.requests(), before)
	}
	assert.Len(t, drain(seq, true).ids, len(bank.rows))
}

// A hold that closes with another amount between two pages keeps its id, its
// time and the reverse flag, so it is the operation already given. Rows equal to
// the letter are matched first: the other one of that id is then a new one.
func TestStatementAll_holdClosedAtTheCut(t *testing.T) {
	const hold = `{"id":"H","time":%d,"amount":-1000,"status":"PENDING"}`
	at := func(row string) string { return fmt.Sprintf(row, t0+2) }
	for name, tc := range map[string]struct {
		next []string
		want []string
		cut  []string // the rows of the first page at its last second, the hold if nil
	}{
		"closed": {next: []string{at(`{"id":"H","time":%d,"amount":-900,"status":"DONE"}`)}, want: []string{"W 1", "H -1000"}},
		"closed, another beside": {next: []string{at(`{"id":"N","time":%d,"amount":5}`), at(`{"id":"H","time":%d,"amount":-900}`)},
			want: []string{"W 1", "H -1000", "N 5"}},
		"closed, reversed": {next: []string{at(`{"id":"H","time":%d,"amount":900,"reverse":true}`), at(`{"id":"H","time":%d,"amount":-900}`)},
			want: []string{"W 1", "H -1000", "H 900"}},
		"not closed, another of the id first": {next: []string{at(`{"id":"H","time":%d,"amount":-900}`), at(hold)},
			want: []string{"W 1", "H -1000", "H -900"}},
		"closed, two of the id": {next: []string{at(`{"id":"H","time":%d,"amount":-900}`), at(`{"id":"H","time":%d,"amount":-800}`)},
			want: []string{"W 1", "H -1000", "H -900", "H -800"}}, // which one it was is not known
		"another receipt, then closed": {
			cut:  []string{at(`{"id":"H","time":%d,"amount":-1000,"receiptId":"A","status":"PENDING"}`)},
			next: []string{at(`{"id":"H","time":%d,"amount":-50,"receiptId":"B"}`), at(`{"id":"H","time":%d,"amount":-900,"receiptId":"A","status":"DONE"}`)},
			want: []string{"W 1", "H -1000", "H -50", "H -900"}, // which one is new is not certain
		},
		"the same amount, another receipt": {
			cut:  []string{at(`{"id":"H","time":%d,"amount":-50,"receiptId":"A"}`)},
			next: []string{at(`{"id":"H","time":%d,"amount":-50,"receiptId":"B"}`), at(`{"id":"H","time":%d,"amount":-50,"receiptId":"A"}`)},
			want: []string{"W 1", "H -50", "H -50"},
		},
		"another counterparty": {
			cut:  []string{at(`{"id":"H","time":%d,"amount":-50,"counterName":"A"}`)},
			next: []string{at(`{"id":"H","time":%d,"amount":-60,"counterName":"B"}`)},
			want: []string{"W 1", "H -50", "H -60"},
		},
		"another tax number": {
			cut:  []string{at(`{"id":"H","time":%d,"amount":-50,"counterEdrpou":"A"}`)},
			next: []string{at(`{"id":"H","time":%d,"amount":-60,"counterEdrpou":"B"}`)},
			want: []string{"W 1", "H -50", "H -60"},
		},
		"another IBAN": {
			cut:  []string{at(`{"id":"H","time":%d,"amount":-50,"counterIban":"A"}`)},
			next: []string{at(`{"id":"H","time":%d,"amount":-60,"counterIban":"B"}`)},
			want: []string{"W 1", "H -50", "H -60"},
		},
		"another reference": {
			cut:  []string{at(`{"id":"H","time":%d,"amount":-50,"externalReference":"A"}`)},
			next: []string{at(`{"id":"H","time":%d,"amount":-60,"externalReference":"B"}`)},
			want: []string{"W 1", "H -50", "H -60"},
		},
		"a later one": {next: []string{at(`{"id":"H","time":%d,"amount":-900}`), fmt.Sprintf(`{"id":"H","time":%d,"amount":-800}`, t0+3)},
			want: []string{"W 1", "H -1000", "H -800"}},
		"one the same, another new": {next: []string{at(hold), at(`{"id":"H","time":%d,"amount":-900}`)}, want: []string{"W 1", "H -1000", "H -900"}},
		"two at the cut, one closed": {
			cut:  []string{at(hold), at(`{"id":"H","time":%d,"amount":-800}`)},
			next: []string{at(hold), at(`{"id":"H","time":%d,"amount":-900}`)},
			want: []string{"W 1", "H -1000", "H -800"},
		},
		"closed with a receipt, a new one without": {
			next: []string{at(`{"id":"H","time":%d,"amount":-900,"receiptId":"A","status":"DONE"}`), at(`{"id":"H","time":%d,"amount":-50}`)},
			want: []string{"W 1", "H -1000", "H -900", "H -50"},
		},
		"closed with a receipt": {
			next: []string{at(`{"id":"H","time":%d,"amount":-900,"receiptId":"A","status":"DONE"}`)},
			want: []string{"W 1", "H -1000", "H -900"},
		},
		"two without an id": {
			cut:  []string{at(`{"time":%d,"amount":-800}`)},
			next: []string{at(`{"time":%d,"amount":-900}`)},
			want: []string{"W 1", " -800", " -900"},
		},
		"no id": {next: []string{at(`{"id":" ","time":%d,"amount":-900}`)}, want: []string{"W 1", "H -1000", "  -900"}},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.cut == nil {
				tc.cut = []string{at(hold)}
			}
			calls := 0
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				rows := append([]string{fmt.Sprintf(`{"id":"W","time":%d,"amount":1}`, t0)}, tc.cut...)
				if calls++; calls > 1 {
					rows = tc.next
				}
				// The bank includes the lower bound.
				from, err := strconv.ParseInt(strings.Split(r.URL.Path, "/")[5], 10, 64)
				assert.NoError(t, err)
				rows = slices.DeleteFunc(slices.Clone(rows), func(row string) bool {
					var at struct{ Time int64 }
					assert.NoError(t, json.Unmarshal([]byte(row), &at))

					return at.Time < from
				})
				_, _ = w.Write([]byte("[" + strings.Join(rows, ",") + "]"))
			})
			var got []string
			for op, err := range c.StatementAll(context.Background(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+9, 0), len(tc.cut)+1) {
				require.NoError(t, err)
				got = append(got, fmt.Sprintf("%s %d", op.ID, op.Amount.Minor))
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// Random statements, short and long, whose seconds hold operations with shared
// ids, receipts and amounts, and holds that close between two requests, some
// with another amount or with a receipt, reference or counterparty that was not
// there. No operation of the bank may be missing: each has a yielded one of its
// own that is equal to it before or after it closed.
func TestStatementAll_propertyNothingMissing(t *testing.T) {
	type op struct {
		first, last  StatementItem
		hold, closed bool
	}
	pick := func(rng *rand.Rand, of ...string) string { return of[rng.IntN(len(of))] }
	changedAtACut, twice := 0, 0
	for seed := range uint64(1500) {
		rng := rand.New(rand.NewPCG(seed, 29))
		seconds, most := 1+rng.IntN(3), 5
		if seed%4 == 3 {
			seconds, most = 5+rng.IntN(5), 9
		}
		var ops []op
		for s := range seconds {
			for range rng.IntN(most) {
				var o op
				o.first = StatementItem{ID: pick(rng, "X", "X", "Y", " "), ReceiptID: pick(rng, "", "", "A"),
					CounterName: pick(rng, "", "N"), Reverse: rng.IntN(6) == 0, Status: OperationDone}
				o.first.Time.Time = time.Unix(t0+int64(s), 0)
				o.first.Amount.Minor = int64(1 + rng.IntN(3))
				o.last = o.first
				if o.hold = rng.IntN(2) == 0; o.hold {
					o.first.Status = OperationPending
					o.last.Amount.Minor = int64(1 + rng.IntN(3))
					for _, field := range []*string{&o.last.ReceiptID, &o.last.ExternalReference, &o.last.CounterName, &o.last.CounterIBAN, &o.last.CounterEdrpou} {
						if *field == "" && rng.IntN(6) == 0 {
							*field = pick(rng, "A", "N")
						}
					}
				}
				ops = append(ops, o)
			}
		}
		changing := seed%5 != 0
		w := statementWalk{pageSize: 2 + rng.IntN(6), lo: t0, hi: t0 + 20}
		w.fetch = func(lo, hi int64, limit int) (*statementPage, error) {
			// The order within a second is not promised.
			rng.Shuffle(len(ops), func(i, j int) { ops[i], ops[j] = ops[j], ops[i] })
			slices.SortStableFunc(ops, func(a, b op) int { return a.first.Time.Compare(b.first.Time.Time) })
			var page StatementItems
			for i := range ops {
				o := &ops[i]
				if changing && len(w.seen) > 0 && o.hold && !o.closed && rng.IntN(2) == 0 {
					o.closed = true
					changedAtACut++
				}
				item := o.first
				if o.closed {
					item = o.last
				}
				if ts := item.Time.Unix(); ts >= lo && ts <= hi && len(page) < limit {
					page = append(page, item)
				}
			}

			return &statementPage{items: page, came: len(page)}, nil
		}
		var got []StatementItem
		for item, err := range w.run {
			require.NoError(t, err, "seed %d", seed)
			got = append(got, item)
		}
		// Each operation is paired with one of got.
		owner := make([]int, len(got))
		for i := range owner {
			owner[i] = -1
		}
		var pair func(n int, tried []bool) bool
		pair = func(n int, tried []bool) bool {
			for i, item := range got {
				if tried[i] || item != ops[n].first && item != ops[n].last {
					continue
				}
				tried[i] = true
				if owner[i] < 0 || pair(owner[i], tried) {
					owner[i] = n

					return true
				}
			}

			return false
		}
		for n, o := range ops {
			require.True(t, pair(n, make([]bool, len(got))), "seed %d: missing %#v", seed, o.last.Amount)
		}
		if twice += len(got) - len(ops); !changing {
			require.Len(t, got, len(ops), "seed %d", seed)
		}
	}
	assert.Greater(t, changedAtACut, 600)
	assert.Positive(t, twice)
}

// A page of the largest size within the second where the last one was cut does
// not have all of it, so an operation that changed proves nothing.
func TestStatementWalk_givenOnAPartOfTheSecond(t *testing.T) {
	hold := StatementItem{ID: "H", Status: OperationPending}
	closed := StatementItem{ID: "H", Status: OperationDone}
	w := statementWalk{seen: map[statementKey]int{keyOf(hold): 1}}
	assert.Equal(t, []bool{false}, w.given(StatementItems{closed}, false))
	assert.Equal(t, []bool{true}, w.given(StatementItems{closed}, true))
	assert.Equal(t, []bool{false, true}, w.given(StatementItems{closed, hold}, false))

	// One of two is gone from the bank: the other is still the one it was.
	a, b, aClosed := hold, hold, closed
	a.ReceiptID, b.ReceiptID, aClosed.ReceiptID = "A", "B", "A"
	w = statementWalk{seen: map[statementKey]int{keyOf(a): 1, keyOf(b): 1}}
	assert.Equal(t, []bool{true}, w.given(StatementItems{aClosed}, true))
}

// Whatever rows cannot be read, the walk gives each of the others once and
// reports every bad one.
func TestStatementAll_unreadableRowsProperty(t *testing.T) {
	paged := 0
	for seed := range uint64(300) {
		rng := rand.New(rand.NewPCG(seed, 0x677))
		var rows []fakeRow
		want, bad, untimed := []string{}, 0, false
		ts := t0
		pageSize := 2 + rng.IntN(5)
		for i := range 5 + rng.IntN(40) {
			ts += rng.Int64N(3)
			row := fakeRow{id: fmt.Sprintf("r%d", i), ts: ts, fields: fmt.Sprintf(`"id":"r%d","amount":1`, i)}
			switch rng.IntN(12) {
			case 0:
				row.fields = fmt.Sprintf(`"id":"r%d","amount":"x"`, i)
			case 1:
				row.fields = fmt.Sprintf(`"id":"r%d"`, i)
			case 2: // the last of the two times counts, so the bank still sorts it
				row.fields, untimed = fmt.Sprintf(`"id":"r%d","amount":1,"time":null`, i), true
			case 3:
				row.fields, untimed = fmt.Sprintf(`"id":"r%d","amount":1,"time":"x"`, i), true
			default:
				want = append(want, row.id)
				bad--
			}
			bad++
			rows = append(rows, row)
		}
		bank := newFakeBank(t, rows)
		bank.excludesFrom = seed%2 == 0
		got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001",
			time.Unix(t0, 0), time.Unix(ts, 0), pageSize), false)
		require.ElementsMatch(t, want, got.ids, "seed %d", seed)
		if untimed {
			require.GreaterOrEqual(t, len(got.errs), bad, "seed %d", seed)
		} else {
			require.Len(t, got.errs, bad, "seed %d", seed)
		}
		for _, err := range got.errs {
			_, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok, "seed %d: %v", seed, err)
		}
		if len(bank.requests()) > 2 {
			paged++
		}
	}
	assert.Greater(t, paged, 100)
}

// Rows that cannot be read but for their time move the walk as the others do,
// however many come together.
func TestStatementAll_manyUnreadableRowsWithATime(t *testing.T) {
	for _, n := range []int{1, 498, 499, 500, 501, 700, 1200} {
		rows := []fakeRow{{id: "g1", ts: t0}}
		for i := range n {
			rows = append(rows, fakeRow{id: "bad", ts: t0 + 1 + int64(i), fields: fmt.Sprintf(`"id":"b%d","amount":"x"`, i)})
		}
		end := t0 + int64(n) + 1
		bank := newFakeBank(t, rows, []fakeRow{{id: "g2", ts: end}})
		got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001",
			time.Unix(t0, 0), time.Unix(end, 0), 0), false)
		assert.Equal(t, []string{"g1", "g2"}, got.ids, n)
		assert.Len(t, got.errs, n, "each once")
		for _, err := range got.errs {
			_, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok, "%d: %v", n, err)
		}
		assert.LessOrEqual(t, len(bank.requests()), 2+n/400, n)
	}
}

// The error stands where the row does, and a second with too many operations is
// told also when some of them cannot be read.
func TestStatementAll_placeOfUnreadableRows(t *testing.T) {
	bad := func(ts int64) fakeRow {
		return fakeRow{id: "bad", ts: ts, fields: fmt.Sprintf(`"id":"b%d","amount":"x"`, ts)}
	}
	bank := newFakeBank(t, []fakeRow{{id: "a", ts: t0}, bad(t0 + 1), {id: "c", ts: t0 + 2}})
	var got []string
	for item, err := range bank.client(t).StatementAll(t.Context(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+9, 0), 0) {
		if err != nil {
			got = append(got, "error")
		} else {
			got = append(got, item.Description)
		}
	}
	assert.Equal(t, []string{"a", "error", "c"}, got)

	crowd := rowsAt("x", t0, StatementMaxLimit+1)
	crowd[3] = bad(t0)
	drained := drain(newFakeBank(t, crowd, spread("next", t0+1, 1)).inProcessClient().StatementAll(t.Context(), "UA293220010000026000000000001",
		time.Unix(t0, 0), time.Unix(t0+9, 0), 0), false)
	require.Len(t, drained.errs, 2)
	require.ErrorIs(t, drained.errs[1], ErrStatementOverflow)
	assert.Len(t, drained.ids, StatementMaxLimit-1+1)
}

// A time that goes back is no place: the row is reported, and the walk goes on.
func TestStatementAll_unreadableRowOutOfOrder(t *testing.T) {
	for _, at := range []int64{t0 + 1, t0 + 8, t0 - 500, t0 + 500} {
		body := fmt.Sprintf(`[{"id":"a","time":%d,"amount":1,"description":"a"},{"id":"x","time":%d,"amount":"x"},{"id":"b","time":%d,"amount":1,"description":"b"}]`, t0+3, at, t0+5)
		got := drain(clientAnswering(t, body).StatementAll(t.Context(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+10, 0), 0), false)
		assert.Equal(t, []string{"a", "b"}, got.ids, at)
		require.Len(t, got.errs, 1)
		row, ok := errors.AsType[*monobank.RowError](got.errs[0])
		require.True(t, ok)
		assert.Equal(t, 1, row.Index)
	}

	// Nor among such rows: the second one goes back, and the error comes first.
	// Two rows alike keep their numbers.
	bad := func(at int64) string { return fmt.Sprintf(`{"id":"x","time":%d,"amount":"x"}`, at) }
	for body, want := range map[string][]int{
		bad(t0+4) + "," + bad(t0+2): {1, 0},
		bad(t0+4) + "," + bad(t0+4): {0, 1},
	} {
		got := drain(clientAnswering(t, "["+body+"]").StatementAll(t.Context(), "UA293220010000026000000000001", time.Unix(t0, 0), time.Unix(t0+10, 0), 0), false)
		var rows []int
		for _, err := range got.errs {
			row, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok)
			rows = append(rows, row.Index)
		}
		assert.Equal(t, want, rows)
	}
}

// Rows without a readable time that fill a page: which second they are of, nothing
// tells, so it is not said that one second is too full, and neither that they hid
// something. Their errors come first.
func TestStatementAll_manyRowsWithoutATime(t *testing.T) {
	for _, n := range []int{499, 500, 700} {
		for _, at := range []int64{t0, t0 + 5} {
			rows := []fakeRow{{id: "g1", ts: at}}
			for i := range n {
				rows = append(rows, fakeRow{id: "bad", ts: at + 1 + int64(i), fields: fmt.Sprintf(`"id":"b%d","amount":1,"time":"x"`, i)})
			}
			end := at + int64(n) + 1
			bank := newFakeBank(t, rows, []fakeRow{{id: "g2", ts: end}})
			got := drain(bank.inProcessClient().StatementAll(t.Context(), "UA293220010000026000000000001",
				time.Unix(t0, 0), time.Unix(end, 0), 0), false)
			assert.Equal(t, []string{"g1"}, got.ids, n)
			require.Len(t, got.errs, StatementMaxLimit, "%d, %d", n, at)
			for _, err := range got.errs[:StatementMaxLimit-1] {
				_, ok := errors.AsType[*monobank.RowError](err)
				require.True(t, ok, "%v", err)
			}
			last := got.errs[StatementMaxLimit-1]
			require.ErrorIs(t, last, ErrStatementOrder)
			require.NotErrorIs(t, last, ErrStatementOverflow)
			require.ErrorContains(t, last, "499 operations of a full page have no usable time")
			_, ok := errors.AsType[*monobank.RowError](last)
			assert.False(t, ok)
			assert.LessOrEqual(t, len(bank.requests()), 4)
		}
	}
}

// Such rows before the first one with a time.
func TestStatementAll_rowsWithoutATimeFirst(t *testing.T) {
	for at, text := range map[int64]string{
		t0:     "499 operations of a full page have no usable time",
		t0 + 5: "may have hidden operations before it: 499 without a usable time came",
	} {
		var rows []string
		for i := range StatementMaxLimit - 1 {
			rows = append(rows, fmt.Sprintf(`{"id":"b%d","amount":1,"time":null}`, i))
		}
		rows = append(rows, fmt.Sprintf(`{"id":"g1","amount":1,"time":%d}`, at))
		got := drain(clientAnswering(t, "["+strings.Join(rows, ",")+"]").StatementAll(t.Context(), "UA293220010000026000000000001",
			time.Unix(t0, 0), time.Unix(t0+9, 0), 0), false)
		require.Len(t, got.errs, StatementMaxLimit, at)
		_, ok := errors.AsType[*monobank.RowError](got.errs[0])
		assert.True(t, ok)
		last := got.errs[StatementMaxLimit-1]
		require.ErrorIs(t, last, ErrStatementOrder)
		require.ErrorContains(t, last, text)
	}
}

// One between two of the same second is of that second.
func TestStatementAll_overflowAroundARowWithoutATime(t *testing.T) {
	crowd := rowsAt("x", t0, StatementMaxLimit+1)
	crowd[3] = fakeRow{id: "bad", ts: t0, fields: `"id":"b","amount":1,"time":"x"`}
	got := drain(newFakeBank(t, crowd, spread("next", t0+1, 1)).inProcessClient().StatementAll(t.Context(), "UA293220010000026000000000001",
		time.Unix(t0, 0), time.Unix(t0+9, 0), 0), false)
	require.Len(t, got.errs, 2)
	require.ErrorIs(t, got.errs[1], ErrStatementOverflow)
	assert.Len(t, got.ids, StatementMaxLimit)
}

// The number of a row without a time counts the unreadable rows before it, and
// one of the second before the period is nobody's loss.
func TestStatementAll_numbersOfUnreadableRows(t *testing.T) {
	body := fmt.Sprintf(`[{"id":"early","time":%d},null,{"id":"x","time":%d},{"id":"y","amount":1},{"id":"z","amount":1}]`, t0-1, t0)
	got := drain(clientAnswering(t, body).StatementAll(context.Background(), "UA293220010000026000000000001",
		time.Unix(t0, 0), time.Unix(t0+10, 0), 0), false)
	var rows []int
	for _, err := range got.errs {
		row, ok := errors.AsType[*monobank.RowError](err)
		require.True(t, ok)
		rows = append(rows, row.Index)
	}
	assert.Equal(t, []int{1, 3, 4, 2}, rows, "those without a time come first")
}

// A full page of one second may hide what is before it, also when the operation
// there cannot be read.
func TestStatementAll_unreadableRowHiddenBeforeACrowdedSecond(t *testing.T) {
	bank := newFakeBank(t, []fakeRow{{id: "hidden", ts: t0 + 1, fields: `"id":"hidden"`}}, rowsAt("burst", t0+5, StatementMaxLimit))
	bank.newestFirst = true
	got := drain(bank.inProcessClient().StatementAll(context.Background(), "UA293220010000026000000000001",
		time.Unix(t0, 0), time.Unix(t0+5, 0), 0), false)
	require.Len(t, got.errs, 1)
	require.ErrorIs(t, got.errs[0], ErrStatementOrder)
	assert.Empty(t, got.ids)
}

// Nothing tells where such a page ends, so the rest cannot be asked for.
func TestStatementAll_fullPageWithoutATime(t *testing.T) {
	for _, n := range []int{StatementMaxLimit, StatementMaxLimit - 1} {
		body := "[" + strings.TrimSuffix(strings.Repeat(`{"id":"a","amount":1},`, n), ",") + "]"
		got := drain(clientAnswering(t, body).StatementAll(context.Background(), "UA293220010000026000000000001",
			time.Unix(t0, 0), time.Unix(t0+10, 0), 0), false)
		assert.Empty(t, got.ids)
		last := got.errs[len(got.errs)-1]
		_, only := errors.AsType[*monobank.RowError](last)
		assert.Equal(t, n < StatementMaxLimit, only)
		if n == StatementMaxLimit {
			require.ErrorIs(t, last, ErrStatementOrder)
			require.Len(t, got.errs, n+1)
		} else {
			require.Len(t, got.errs, n)
		}
	}
}

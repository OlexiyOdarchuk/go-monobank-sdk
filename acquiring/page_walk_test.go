package acquiring_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// The rules and the limits here are those of PageWalk in monobank-rs
// (crates/monobank-acquiring/src/pages.rs), as #655 asks.

// pageBody is a page for both iterators, with a row for each id, a letter. A
// charge has no id, so there the letter is the second of its chargedAt.
// pagination is JSON.
func pageBody(pagination string, ids ...string) string {
	rows := make([]string, len(ids))
	for i, id := range ids {
		rows[i] = fmt.Sprintf(`{"subscriptionId":%q,"chargedAt":"2026-01-01T00:00:%02dZ","status":"success","amount":2,"ccy":980}`, id, id[0]-'a')
	}
	list := "[" + strings.Join(rows, ",") + "]"

	return `{"list":` + list + `,"payments":` + list + `,"pagination":` + pagination + `}`
}

func paging(current, total int) string {
	return fmt.Sprintf(`{"currentPage":%d,"totalPages":%d}`, current, total)
}

// walked is what a walk gave: its rows, its last error and how many pages it
// asked for.
type walked struct {
	ids   string
	err   error
	asked int
}

func walkSubscriptions(t *testing.T, first int, bodies ...string) walked {
	t.Helper()
	cli, asked := countedPages(t, bodies...)
	var out walked
	for s, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0), Page: first}) {
		require.NoError(t, out.err, "the walk goes on after its last error")
		out.ids, out.err = out.ids+s.SubscriptionID, err
	}
	out.asked = *asked

	return out
}

func walkPayments(t *testing.T, first int, bodies ...string) walked {
	t.Helper()
	cli, asked := countedPages(t, bodies...)
	var out walked
	for p, err := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{
		SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0), Page: first,
	}) {
		require.NoError(t, out.err, "the walk goes on after its last error")
		if out.err = err; err != nil {
			continue
		}
		at, err := p.ChargedAtTime()
		require.NoError(t, err)
		out.ids += string(rune('a' + at.Second()))
	}
	out.asked = *asked

	return out
}

func TestSubscriptionsAll_pageAskedFor(t *testing.T) {
	const other = "currentPage"
	for name, tc := range map[string]struct {
		first  int
		bodies []string
		ids    string
		err    string // a part of the last error, "" for none
	}{
		"from 1":            {0, []string{pageBody(paging(1, 2), "a"), pageBody(paging(2, 2), "b")}, "ab", ""},
		"from the third":    {3, []string{pageBody(paging(3, 4), "a"), pageBody(paging(4, 4), "b")}, "ab", ""},
		"the first again":   {1, []string{pageBody(paging(1, 2), "a"), pageBody(paging(1, 2), "a")}, "a", other},
		"0 for the third":   {3, []string{pageBody(paging(0, 5), "a")}, "", other},
		"1 for the third":   {3, []string{pageBody(paging(1, 5), "a")}, "", other},
		"4 for the third":   {3, []string{pageBody(paging(4, 5), "a")}, "", other},
		"the last is wrong": {3, []string{pageBody(paging(1, 2), "a")}, "", other},
		"an empty page":     {1, []string{pageBody(paging(7, 9))}, "", other},
		"negative":          {1, []string{pageBody(paging(-1, 2), "a")}, "", other},
		"not given":         {1, []string{pageBody(`{"totalPages":2}`, "a"), pageBody(`{"totalPages":2}`, "b")}, "ab", ""},
		"null":              {1, []string{pageBody(`{"currentPage":null,"totalPages":1}`, "a")}, "a", ""},
		// The pagination cannot be read then, its totalPages included.
		"not a number": {1, []string{pageBody(`{"currentPage":"x","totalPages":1}`, "a")}, "a", "totalPages"},

		"from 0":              {1, []string{pageBody(paging(0, 3), "a"), pageBody(paging(1, 3), "b"), pageBody(paging(2, 3), "c")}, "abc", ""},
		"from 0, no rows":     {1, []string{pageBody(paging(0, 0))}, "", ""},
		"from 0, one page":    {1, []string{pageBody(paging(0, 1), "a")}, "a", ""},
		"from 0, the third":   {3, []string{pageBody(paging(2, 3), "a")}, "a", ""},
		"from 0, then from 1": {1, []string{pageBody(paging(0, 3), "a"), pageBody(paging(1, 3), "b"), pageBody(paging(3, 3), "c")}, "ab", other},
		"from 1, then from 0": {1, []string{pageBody(paging(1, 3), "a"), pageBody(paging(1, 3), "b")}, "a", other},
		"from 0, stuck":       {1, []string{pageBody(paging(0, 3), "a"), pageBody(paging(0, 3), "a")}, "a", other},
		// What the bank counts from is settled by the first number it gives.
		"0 for the second": {1, []string{pageBody(`{"totalPages":3}`, "a"), pageBody(paging(1, 3), "b"), pageBody(paging(2, 3), "c")}, "abc", ""},
		"0 is a number":    {1, []string{pageBody(paging(1, 2), "a"), pageBody(paging(0, 2), "b")}, "a", other},
	} {
		t.Run(name, func(t *testing.T) {
			for _, walk := range []func(*testing.T, int, ...string) walked{walkSubscriptions, walkPayments} {
				got := walk(t, tc.first, tc.bodies...)
				assert.Equal(t, tc.ids, got.ids)
				assert.Equal(t, len(tc.bodies), got.asked)
				if tc.err == "" {
					require.NoError(t, got.err)

					continue
				}
				require.ErrorContains(t, got.err, tc.err)
				require.ErrorIs(t, got.err, monobank.ErrEmptyResponse)
			}
		})
	}
}

func TestSubscriptionsAll_samePageInARow(t *testing.T) {
	const (
		total = `{"totalPages":100}`
		last  = `{"totalPages":3}`
	)
	a, b, empty := pageBody(total, "a"), pageBody(total, "b"), pageBody(total)
	for name, tc := range map[string]struct {
		bodies []string
		ids    string
		fails  bool
	}{
		"three":                 {[]string{a, a, a}, "a", true},
		"another between":       {[]string{a, a, b, a, a, a}, "ab", true},
		"an empty between":      {[]string{a, a, empty, a}, "a", true},
		"the third is the last": {[]string{pageBody(last, "a"), pageBody(last, "a"), pageBody(last, "a")}, "a", false},
	} {
		t.Run(name, func(t *testing.T) {
			for _, got := range []walked{walkSubscriptions(t, 1, tc.bodies...), walkPayments(t, 1, tc.bodies...)} {
				assert.Equal(t, tc.ids, got.ids)
				assert.Equal(t, len(tc.bodies), got.asked)
				if !tc.fails {
					require.NoError(t, got.err)

					continue
				}
				require.ErrorContains(t, got.err, "same page 3 times in a row")
				require.ErrorIs(t, got.err, monobank.ErrEmptyResponse)
			}
		})
	}
}

// The readable rows of two pages can be alike while the others are not.
func TestSubscriptionsAll_samePageWithBadRows(t *testing.T) {
	page := func(bad string) string {
		return `{"list":[{"subscriptionId":"a","status":"active","amount":2},{"subscriptionId":"` + bad + `"}],"pagination":{"totalPages":5}}`
	}
	walk := func(bodies ...string) (ids string, errs []string, asked int) {
		cli, n := countedPages(t, bodies...)
		for s, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
			if ids += s.SubscriptionID; err != nil {
				errs = append(errs, err.Error())
			}
		}

		return ids, errs, *n
	}
	ids, errs, asked := walk(page("v"), page("w"), page("x"), page("y"), page("z"))
	assert.Equal(t, "a", ids)
	assert.Len(t, errs, 5)
	assert.Equal(t, 5, asked)

	ids, errs, asked = walk(page("v"), page("v"), page("v"))
	assert.Equal(t, "a", ids)
	assert.Len(t, errs, 3)
	assert.Contains(t, errs[2], "same page")
	assert.Equal(t, 3, asked)
}

func TestSubscriptionsAll_rowGivenOnce(t *testing.T) {
	const total = `{"totalPages":3}`
	for _, walk := range []func(*testing.T, int, ...string) walked{walkSubscriptions, walkPayments} {
		got := walk(t, 1, pageBody(total, "a", "b"), pageBody(total, "b", "c"), pageBody(total, "a", "d"))
		require.NoError(t, got.err)
		assert.Equal(t, "abcd", got.ids)

		// Rows alike on one page are the bank's own.
		got = walk(t, 1, pageBody(total, "a", "a"), pageBody(total, "a", "b", "b"), pageBody(total, "b"))
		require.NoError(t, got.err)
		assert.Equal(t, "aabb", got.ids)
	}
}

// The API gives a charge no id: its moment tells it, with the status, the
// amount and the currency the same. Without a readable moment nothing does.
func TestSubscriptionPaymentsAll_whatTellsACharge(t *testing.T) {
	const first = `{"chargedAt":"2026-01-01T10:00:00Z","status":"failed","amount":2,"ccy":980}`
	for name, tc := range map[string]struct {
		first, second string
		given         int
	}{
		"the same":                 {first, first, 1},
		"the same moment":          {first, `{"chargedAt":"2026-01-01T12:00:00.000+02:00","status":"failed","amount":2,"ccy":980}`, 1},
		"another moment":           {first, `{"chargedAt":"2026-01-01T10:00:01Z","status":"failed","amount":2,"ccy":980}`, 2},
		"a part of a second":       {first, `{"chargedAt":"2026-01-01T10:00:00.001Z","status":"failed","amount":2,"ccy":980}`, 2},
		"another status":           {first, `{"chargedAt":"2026-01-01T10:00:00Z","status":"success","amount":2,"ccy":980}`, 2},
		"another amount":           {first, `{"chargedAt":"2026-01-01T10:00:00Z","status":"failed","amount":3,"ccy":980}`, 2},
		"another currency":         {first, `{"chargedAt":"2026-01-01T10:00:00Z","status":"failed","amount":2,"ccy":840}`, 2},
		"no date":                  {`{"status":"failed","amount":2,"ccy":980}`, `{"status":"failed","amount":2,"ccy":980}`, 2},
		"a null date":              {`{"chargedAt":null,"status":"failed","amount":2,"ccy":980}`, `{"chargedAt":null,"status":"failed","amount":2,"ccy":980}`, 2},
		"an unreadable date":       {`{"chargedAt":"yesterday","status":"failed","amount":2,"ccy":980}`, `{"chargedAt":"yesterday","status":"failed","amount":2,"ccy":980}`, 2},
		"year 1, which is no date": {`{"chargedAt":"0001-01-01T00:00:00Z","status":"failed","amount":2,"ccy":980}`, `{"chargedAt":"0001-01-01T00:00:00Z","status":"failed","amount":2,"ccy":980}`, 2},
	} {
		t.Run(name, func(t *testing.T) {
			page := func(row string) string { return `{"payments":[` + row + `],"pagination":{"totalPages":2}}` }
			given := 0
			for _, err := range pages(t, page(tc.first), page(tc.second)).SubscriptionPaymentsAll(t.Context(),
				acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0)}) {
				require.NoError(t, err)
				given++
			}
			assert.Equal(t, tc.given, given)
		})
	}
}

func TestSubscriptionListAll_stopOnAnotherPage(t *testing.T) {
	cli, asked := countedPages(t, pageBody(paging(1, 3), "a"), pageBody(paging(2, 3), "a", "b"))
	var ids string
	for s, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
		require.NoError(t, err)
		if ids += s.SubscriptionID; ids == "ab" {
			break
		}
	}
	assert.Equal(t, "ab", ids)
	assert.Equal(t, 2, *asked)
}

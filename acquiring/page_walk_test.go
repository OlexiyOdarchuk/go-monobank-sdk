package acquiring_test

import (
	"errors"
	"fmt"
	"iter"
	"math/rand/v2"
	"regexp"
	"slices"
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
	subscriptions, charges := make([]string, len(ids)), make([]string, len(ids))
	for i, id := range ids {
		subscriptions[i] = fmt.Sprintf(`{"subscriptionId":%q,"status":"active","amount":2}`, id)
		charges[i] = fmt.Sprintf(`{"chargedAt":"2026-01-01T00:00:%02dZ","status":"success","amount":2,"ccy":980}`, id[0]-'a')
	}

	return `{"list":[` + strings.Join(subscriptions, ",") + `],"payments":[` + strings.Join(charges, ",") + `],"pagination":` + pagination + `}`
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
	const (
		other = "was asked for"
		pages = "totalPages"
	)
	for name, tc := range map[string]struct {
		first  int
		bodies []string
		ids    string
		err    string // a part of the last error, "" for none
	}{
		"from 1":          {0, []string{pageBody(paging(1, 2), "a"), pageBody(paging(2, 2), "b")}, "ab", ""},
		"from the third":  {3, []string{pageBody(paging(3, 4), "a"), pageBody(paging(4, 4), "b")}, "ab", ""},
		"the first again": {1, []string{pageBody(paging(1, 2), "a"), pageBody(paging(1, 2), "a")}, "a", other},
		"0 for the third": {3, []string{pageBody(paging(0, 5), "a")}, "", other},
		"1 for the third": {3, []string{pageBody(paging(1, 5), "a")}, "", other},
		"4 for the third": {3, []string{pageBody(paging(4, 5), "a")}, "", other},
		"an empty page":   {1, []string{pageBody(paging(7, 9))}, "", other},
		"negative":        {1, []string{pageBody(paging(-1, 2), "a")}, "", other},
		"not given":       {1, []string{pageBody(`{"totalPages":2}`, "a"), pageBody(`{"totalPages":2}`, "b")}, "ab", ""},
		"null":            {1, []string{pageBody(`{"currentPage":null,"totalPages":1}`, "a")}, "a", ""},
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

		// Past the end the bank may answer with the last page and its number.
		"the list shrinks":          {1, []string{pageBody(paging(1, 3), "a", "b"), pageBody(paging(1, 1), "a", "c")}, "abc", ""},
		"the list shrinks later":    {1, []string{pageBody(paging(1, 4), "a"), pageBody(paging(2, 4), "b"), pageBody(paging(2, 2), "b")}, "ab", ""},
		"the list shrinks, from 0":  {1, []string{pageBody(paging(0, 4), "a"), pageBody(paging(1, 4), "b"), pageBody(paging(1, 2), "c")}, "abc", ""},
		"started past the end":      {5, []string{pageBody(paging(3, 3), "a")}, "a", ""},
		"started past, from 0":      {5, []string{pageBody(paging(2, 3), "a")}, "a", ""},
		"past, not the last":        {5, []string{pageBody(paging(1, 3), "a")}, "", other},
		"past, more than there are": {5, []string{pageBody(paging(9, 3), "a")}, "", other},
		"past, settled from 1":      {1, []string{pageBody(paging(1, 4), "a"), pageBody(paging(2, 4), "b"), pageBody(paging(1, 2), "c")}, "ab", other},
		"past, settled from 0":      {1, []string{pageBody(paging(0, 5), "a"), pageBody(paging(1, 5), "b"), pageBody(paging(2, 5), "c"), pageBody(paging(2, 2), "d")}, "abc", other},
		// Rows of the page asked for, and fewer pages than that: one is wrong.
		"past, with rows":                 {1, []string{pageBody(paging(1, 5), "a"), pageBody(paging(2, 1), "b")}, "a", pages},
		"past, with rows, from 0":         {1, []string{pageBody(paging(0, 5), "a"), pageBody(paging(1, 1), "b")}, "a", pages},
		"past, with rows, later":          {1, []string{pageBody(paging(1, 5), "a"), pageBody(paging(2, 5), "b"), pageBody(paging(3, 2), "c")}, "ab", pages},
		"past, with rows, later, from 0":  {1, []string{pageBody(paging(0, 5), "a"), pageBody(paging(1, 5), "b"), pageBody(paging(2, 2), "c")}, "ab", pages},
		"past, no rows":                   {1, []string{pageBody(paging(1, 5), "a"), pageBody(paging(2, 1))}, "a", ""},
		"past, no rows, from 0":           {1, []string{pageBody(paging(0, 5), "a"), pageBody(paging(1, 1))}, "a", ""},
		"past, no number":                 {1, []string{pageBody(paging(1, 5), "a"), pageBody(`{"totalPages":1}`, "b")}, "a", pages},
		"past, no number, one given":      {1, []string{pageBody(paging(1, 5), "a", "b"), pageBody(`{"totalPages":1}`, "b")}, "ab", ""},
		"past, no number, an early one":   {1, []string{pageBody(paging(1, 5), "a"), pageBody(paging(2, 5), "b"), pageBody(`{"totalPages":1}`, "a")}, "ab", ""},
		"past, no number, one is new":     {1, []string{pageBody(paging(1, 5), "a", "b"), pageBody(`{"totalPages":1}`, "b", "c")}, "ab", pages},
		"past, no number, no rows":        {1, []string{pageBody(paging(1, 5), "a"), pageBody(`{"totalPages":1}`)}, "a", ""},
		"started past, no number":         {5, []string{pageBody(`{"totalPages":3}`, "a")}, "", pages},
		"started past, neither":           {5, []string{pageBody(`{"totalPages":3}`)}, "", ""},
		"started past, with rows":         {5, []string{pageBody(paging(5, 3), "a")}, "", pages},
		"started past, with rows, from 0": {5, []string{pageBody(paging(4, 3), "a")}, "", pages},
		"started past, no rows":           {5, []string{pageBody(paging(5, 3))}, "", ""},
		"started past, no rows, from 0":   {5, []string{pageBody(paging(4, 3))}, "", ""},
		// 4 is the last page from 1, or the one asked for from 0: past the end
		// either way.
		"started past, either count": {5, []string{pageBody(paging(4, 4), "a")}, "a", ""},
		"the last, but not past":     {1, []string{pageBody(paging(1, 3), "a"), pageBody(paging(2, 3), "b"), pageBody(paging(2, 3), "b")}, "ab", other},
		"0, no count of its own":     {1, []string{pageBody(paging(1, 3), "a"), pageBody(`{"currentPage":0}`, "b")}, "a", other},
		"past by an earlier count":   {1, []string{pageBody(paging(1, 2), "a"), pageBody(paging(2, 3), "b"), pageBody(`{"currentPage":2}`, "b")}, "ab", other},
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

// A totalPages of 0 is the end if there are no rows, and nothing beside rows.
func TestSubscriptionsAll_noPages(t *testing.T) {
	for name, tc := range map[string]struct {
		bodies []string
		ids    string
		err    string
	}{
		"no rows at all":           {[]string{pageBody(paging(1, 0))}, "", ""},
		"the list is emptied":      {[]string{pageBody(paging(1, 3), "a"), pageBody(paging(2, 0))}, "a", ""},
		"emptied, the first given": {[]string{pageBody(paging(1, 3), "a"), pageBody(paging(1, 0))}, "a", ""},
		"emptied, no number":       {[]string{pageBody(`{"totalPages":3}`, "a"), pageBody(`{"totalPages":0}`)}, "a", ""},
		"beside rows":              {[]string{pageBody(paging(1, 3), "a"), pageBody(paging(2, 0), "b"), pageBody(paging(3, 3), "c")}, "abc", ""},
		"beside rows, none known":  {[]string{pageBody(paging(1, 0), "a")}, "a", "totalPages"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, walk := range []func(*testing.T, int, ...string) walked{walkSubscriptions, walkPayments} {
				got := walk(t, 1, tc.bodies...)
				assert.Equal(t, tc.ids, got.ids)
				assert.Equal(t, len(tc.bodies), got.asked)
				if tc.err == "" {
					require.NoError(t, got.err)

					continue
				}
				require.ErrorContains(t, got.err, tc.err)
			}
		})
	}

	// A row that cannot be read is a row.
	cli, asked := countedPages(t, `{"list":[{}],"pagination":{"totalPages":2}}`, `{"list":[{}],"pagination":{"totalPages":0}}`)
	errs := 0
	for _, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
		require.ErrorContains(t, err, "list[0]")
		errs++
	}
	assert.Equal(t, 2, errs)
	assert.Equal(t, 2, *asked)
}

// Rows that cannot be read are rows too: the page is not an empty one past the
// end.
func TestSubscriptionsAll_unreadableRowsPastTheEnd(t *testing.T) {
	for from, numbers := range [][2]int{{0, 1}, {1, 2}} {
		cli, asked := countedPages(t, pageBody(paging(numbers[0], 5), "a"),
			`{"list":[{}],"pagination":`+paging(numbers[1], 1)+`}`)
		var last error
		for _, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
			require.NoError(t, last, "the walk goes on after its last error")
			last = err
		}
		require.ErrorContains(t, last, "totalPages 1", "from %d", from)
		require.ErrorIs(t, last, monobank.ErrEmptyResponse)
		assert.Equal(t, 2, *asked)
	}
}

// Without a date a charge has no key, and an unreadable row has none either. A
// bank that gives its last page once more, with a totalPages below the page
// asked for, has ended the list; one more row than on that page may be the first
// of others.
func TestSubscriptionPaymentsAll_lastPageAgainWithoutKeys(t *testing.T) {
	const a, b, bad = `{"status":"failed","amount":2,"ccy":980}`, `{"status":"failed","amount":3,"ccy":980}`, `{"amount":"x"}`
	page := func(total int, rows ...string) string {
		return fmt.Sprintf(`{"payments":[%s],"pagination":{"totalPages":%d}}`, strings.Join(rows, ","), total)
	}
	for name, tc := range map[string]struct {
		second     []string
		rows, bad  int
		incomplete bool
	}{
		"the same":            {[]string{a, a, bad}, 2, 1, false},
		"a part of it":        {[]string{a}, 2, 1, false},
		"another charge":      {[]string{a, a, b}, 2, 1, true},
		"one more alike":      {[]string{a, a, a}, 2, 1, true},
		"another unreadable":  {[]string{a, `{"amount":"y"}`}, 2, 1, true},
		"one more unreadable": {[]string{bad, bad}, 2, 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			cli, asked := countedPages(t, page(3, a, a, bad), page(1, tc.second...))
			rows, bad := 0, 0
			var last error
			for _, err := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{
				SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0),
			}) {
				if _, ok := errors.AsType[*monobank.RowError](err); ok {
					bad++
				} else if err != nil {
					require.NoError(t, last)
					last = err
				} else {
					rows++
				}
			}
			assert.Equal(t, []int{tc.rows, tc.bad, 2}, []int{rows, bad, *asked})
			if !tc.incomplete {
				require.NoError(t, last)

				return
			}
			require.ErrorContains(t, last, "totalPages 1")
			require.ErrorIs(t, last, monobank.ErrEmptyResponse)
		})
	}
}

// Whatever rows cannot be read, each of the others is given once and in order,
// and each bad one is reported once with its place on its page.
func TestSubscriptionsAll_unreadableRowsProperty(t *testing.T) {
	for seed := range uint64(200) {
		rnd := rand.New(rand.NewPCG(seed, 0x677))
		var bodies, want, got []string
		var places, wantPlaces []int
		id := 0
		total := 1 + rnd.IntN(6)
		for page := 1; page <= total; page++ {
			var rows []string
			for i := range 1 + rnd.IntN(5) {
				id++
				if rnd.IntN(3) == 0 {
					wantPlaces = append(wantPlaces, i)
					rows = append(rows, fmt.Sprintf([]string{`%d`, `[%d]`, `{"subscriptionId":"s%d","amount":"x"}`}[rnd.IntN(3)], id))

					continue
				}
				want = append(want, fmt.Sprintf("s%d", id))
				rows = append(rows, fmt.Sprintf(`{"subscriptionId":"s%d","status":"active","amount":1}`, id))
			}
			number := paging(page, total)
			if seed%2 == 0 {
				number = fmt.Sprintf(`{"totalPages":%d}`, total)
			}
			bodies = append(bodies, `{"list":[`+strings.Join(rows, ",")+`],"pagination":`+number+`}`)
		}
		for s, err := range pages(t, bodies...).SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
			if err == nil {
				got = append(got, s.SubscriptionID)

				continue
			}
			row, ok := errors.AsType[*monobank.RowError](err)
			require.True(t, ok, "seed %d: %v", seed, err)
			places = append(places, row.Index)
		}
		require.Equal(t, want, got, "seed %d", seed)
		require.Equal(t, wantPlaces, places, "seed %d", seed)
	}
}

// A bank that gives the same page for ever, and promises more, does not hold a
// caller who goes on after a RowError.
func TestSubscriptionsAll_badRowsRepeated(t *testing.T) {
	const good, bad = `{"subscriptionId":"a","status":"active","amount":1,"ccy":980,"chargedAt":"2026-01-01T00:00:00Z"}`, `{"subscriptionId":"b"}`
	for name, tc := range map[string]struct {
		rows     string
		numbered bool
		asked    int
		text     string
	}{
		"only bad":           {bad, false, 3, "the same page 3 times in a row"},
		"only bad, numbered": {bad, true, 10, "10 pages in a row without a new row"},
		"both":               {good + "," + bad, false, 3, "the same page 3 times in a row"},
		"both, numbered":     {good + "," + bad, true, 11, "10 pages in a row without a new row"},
		"null, numbered":     {"null", true, 10, "10 pages in a row without a new row"},
	} {
		if tc.numbered {
			tc.asked = 11 // the first page is all new
		}
		for list, walk := range map[string]func(*acquiring.Client) error{
			"list": func(c *acquiring.Client) (last error) {
				return lastOf(c.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}))
			},
			"payments": func(c *acquiring.Client) (last error) {
				return lastOf(c.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "a", DateFrom: time.Unix(statementFrom, 0)}))
			},
		} {
			rows := tc.rows
			if list == "payments" {
				rows = strings.ReplaceAll(rows, `"b"`, `"a"`)
			}
			bodies := make([]string, 20)
			for i := range bodies {
				number := fmt.Sprintf(`{"totalPages":%d}`, i+2)
				if tc.numbered {
					number = paging(i+1, i+2)
				}
				bodies[i] = `{"` + list + `":[` + rows + `],"pagination":` + number + `}`
			}
			cli, asked := countedPages(t, bodies...)
			err := walk(cli)
			require.ErrorContains(t, err, tc.text, "%s, %s", name, list)
			_, ok := errors.AsType[*monobank.RowError](err)
			assert.False(t, ok)
			assert.Equal(t, tc.asked, *asked, "%s, %s", name, list)
		}
	}
}

// A row with nothing to tell it from the others by does not show that the walk
// moves on when an equal one was given before. Such rows are given all the same.
func TestSubscriptionsAll_rowsWithoutAKeyRepeated(t *testing.T) {
	pages := func(list, row string) (bodies []string) {
		for i := range 30 {
			bodies = append(bodies, `{"`+list+`":[`+row+`],"pagination":`+paging(i+1, i+2)+`}`)
		}

		return bodies
	}
	for name, row := range map[string]string{
		"no date":         `{"status":"success","amount":1,"ccy":980}`,
		"unreadable date": `{"status":"success","amount":1,"ccy":980,"chargedAt":"x"}`,
	} {
		cli, asked := countedPages(t, pages("payments", row)...)
		rows := 0
		var last error
		for _, err := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0)}) {
			if last = err; err == nil {
				rows++
			}
		}
		require.ErrorContains(t, last, "10 pages in a row without a new row", name)
		assert.Equal(t, 11, *asked, name)
		assert.Equal(t, 11, rows, name)
	}
	// Two pages of such charges that differ are both new.
	cli, asked := countedPages(t,
		`{"payments":[{"status":"success","amount":1,"ccy":980}],"pagination":`+paging(1, 2)+`}`,
		`{"payments":[{"status":"success","amount":2,"ccy":980}],"pagination":`+paging(2, 2)+`}`)
	require.NoError(t, lastOf(cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0)})))
	assert.Equal(t, 2, *asked)
}

func lastOf[T any](seq iter.Seq2[T, error]) (last error) {
	for _, err := range seq {
		last = err
	}

	return last
}

// Whatever pages the bank repeats, a walk loses no row before it ends, gives none
// twice, and ends: at most ten requests go by without a row that is new.
func TestSubscriptionsAll_repeatedPagesProperty(t *testing.T) {
	stopped := 0
	for seed := range uint64(300) {
		rnd := rand.New(rand.NewPCG(seed, 0x704))
		var pages, bodies []string
		var ids [][]string // of the readable rows
		id := 0
		for range 1 + rnd.IntN(8) {
			var rows, good []string
			for range 1 + rnd.IntN(3) {
				if id++; rnd.IntN(2) == 0 {
					rows = append(rows, fmt.Sprintf(`{"subscriptionId":"s%d","status":"active","chargedAt":"%[1]d"}`, id))
				} else {
					good = append(good, fmt.Sprintf("s%d", id))
					rows = append(rows, fmt.Sprintf(`{"subscriptionId":"s%d","status":"active","amount":%[1]d,"ccy":980,"chargedAt":"2026-01-01T00:00:%02[1]dZ"}`, id))
				}
			}
			pages, ids = append(pages, strings.Join(rows, ",")), append(ids, good)
		}
		numbered := seed%2 == 0
		var order []int
		at := 0
		for i := range 60 {
			if rnd.IntN(3) == 0 && at < len(pages)-1 {
				at++
			}
			order = append(order, at)
			number := `{"totalPages":60}`
			if numbered {
				number = paging(i+1, 60)
			}
			bodies = append(bodies, `{"%s":[`+pages[at]+`],"pagination":`+number+`}`)
		}
		for _, list := range []string{"list", "payments"} {
			all := make([]string, len(bodies))
			for i := range bodies {
				all[i] = fmt.Sprintf(bodies[i], list)
				if list == "payments" { // of the subscription that was asked for
					all[i] = regexp.MustCompile(`"subscriptionId":"s\d+",`).ReplaceAllString(all[i], "")
				}
			}
			cli, asked := countedPages(t, all...)
			var got []string
			var last error
			if list == "list" {
				for s, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
					if last = err; err == nil {
						got = append(got, s.SubscriptionID)
					}
				}
			} else {
				for p, err := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0)}) {
					if last = err; err == nil {
						got = append(got, fmt.Sprintf("s%d", p.Amount))
					}
				}
			}
			var want []string
			for i := range order[:*asked] {
				if i == 0 || order[i] != order[i-1] {
					want = append(want, ids[order[i]]...)
				}
			}
			// The page that ends the walk for being the same a third time gives nothing new.
			require.Equal(t, want, got, "seed %d, %s", seed, list)
			fresh := order[*asked-1] + 1
			require.LessOrEqual(t, *asked, fresh*11, "seed %d, %s", seed, list)
			if *asked < len(bodies) {
				require.Error(t, last)
				_, ok := errors.AsType[*monobank.RowError](last)
				require.False(t, ok)
				stopped++
			}
		}
	}
	assert.Greater(t, stopped, 300)
}

// Pages with nothing but rows already given yield nothing, so the caller
// cannot stop the walk: it has to end by itself.
func TestSubscriptionsAll_pagesWithoutANewRow(t *testing.T) {
	const total = `{"totalPages":100}`
	a, b, empty := pageBody(total, "a"), pageBody(total, "b"), pageBody(total)
	ab := []string{a, b, a, b, a, b, a, b, a, b} // two new ones, then 8 pages of none
	numbered := func(pages, total int) []string {
		bodies := make([]string, pages)
		for i := range bodies {
			bodies[i] = pageBody(paging(i+1, total), "a")
		}

		return bodies
	}
	for name, tc := range map[string]struct {
		bodies []string
		ids    string
		fails  bool
	}{
		"ten":                       {slices.Concat(ab, []string{a, b}), "ab", true},
		"a new row after nine":      {slices.Concat(ab, []string{a, pageBody(total, "a", "c")}, ab), "abc", true},
		"an empty one counts":       {slices.Concat(ab, []string{empty, a}), "ab", true},
		"the pages asked for":       {numbered(11, 100), "a", true},
		"the tenth is the last one": {numbered(11, 11), "a", false},
	} {
		t.Run(name, func(t *testing.T) {
			for _, walk := range []func(*testing.T, int, ...string) walked{walkSubscriptions, walkPayments} {
				got := walk(t, 1, tc.bodies...)
				assert.Equal(t, tc.ids, got.ids)
				assert.Equal(t, len(tc.bodies), got.asked)
				if !tc.fails {
					require.NoError(t, got.err)

					continue
				}
				require.ErrorContains(t, got.err, "10 pages in a row without a new row")
				require.ErrorIs(t, got.err, monobank.ErrEmptyResponse)
			}
		})
	}
}

// The error for a row that cannot be read reaches the caller, who can stop.
func TestSubscriptionListAll_badRowsAreNotSilent(t *testing.T) {
	bodies := make([]string, 13)
	for i := range bodies {
		bodies[i] = fmt.Sprintf(`{"list":[{"subscriptionId":"a","status":"active","amount":2},{"amount":%d}],"pagination":{"currentPage":%d,"totalPages":13}}`, i, i+1)
	}
	cli, asked := countedPages(t, bodies...)
	errs := 0
	for _, err := range cli.SubscriptionListAll(t.Context(), acquiring.SubscriptionListOptions{DateFrom: time.Unix(statementFrom, 0)}) {
		if err != nil {
			require.ErrorContains(t, err, "list[1]")
			errs++
		}
	}
	assert.Equal(t, 13, errs)
	assert.Equal(t, 13, *asked)
}

// A page that says it is the one asked for is not the same page again,
// however alike its rows are.
func TestSubscriptionPaymentsAll_alikeChargesWithoutADate(t *testing.T) {
	const row = `{"status":"failed","amount":2,"ccy":980}`
	walk := func(paginations ...string) (rows int, err error) {
		bodies := make([]string, len(paginations))
		for i, p := range paginations {
			bodies[i] = `{"payments":[` + row + `,` + row + `],"pagination":` + p + `}`
		}
		cli, asked := countedPages(t, bodies...)
		for _, e := range cli.SubscriptionPaymentsAll(t.Context(), acquiring.SubscriptionPaymentsOptions{SubscriptionID: "s", DateFrom: time.Unix(statementFrom, 0)}) {
			if err = e; e == nil {
				rows++
			}
		}
		assert.Equal(t, len(bodies), *asked)

		return rows, err
	}
	rows, err := walk(paging(1, 5), paging(2, 5), paging(3, 5), paging(4, 5), paging(5, 5))
	require.NoError(t, err)
	assert.Equal(t, 10, rows)

	// Without the number nothing tells them apart; in a row means in a row.
	const silent = `{"totalPages":9}`
	rows, err = walk(silent, silent, paging(3, 9), silent, silent, silent)
	require.ErrorContains(t, err, "same page 3 times in a row")
	assert.Equal(t, 10, rows)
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

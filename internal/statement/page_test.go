package statement

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// The spec: the answer is an array. null read as an empty page would end
// a walk with the rows of the window missing and no error.
func TestPage_null(t *testing.T) {
	var p Page
	err := json.Unmarshal([]byte(`null`), &p)
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	assert.Nil(t, p.Rows)
}

func TestPage_rows(t *testing.T) {
	const good = `{"id":"MARK","time":1554466347,"amount":-95000}`
	for name, tc := range map[string]struct {
		body  string
		rows  int
		index int
		want  string // what the error says of the row at index, "" for none
	}{
		"empty list":            {`[]`, 0, 0, ""},
		"only id, time, amount": {`[` + good + `]`, 1, 0, ""},
		"zero time and amount":  {`[{"id":"a","time":0,"amount":0}]`, 1, 0, ""},
		"empty id":              {`[{"id":"","time":1,"amount":1}]`, 1, 0, ""},
		"no id":                 {`[` + good + `,{"time":1,"amount":1}]`, 1, 1, "row 2: no id"},
		"null id":               {`[{"id":null,"time":1,"amount":1}]`, 0, 0, "row 1: no id"},
		"odd id":                {`[` + good + `,{"id":["MARK"],"time":1,"amount":1}]`, 1, 1, "row 2: id cannot be read"},
		"no time":               {`[{"id":"MARK","amount":1},` + good + `]`, 1, 0, "row 1: no time"},
		"null time":             {`[{"id":"MARK","time":null,"amount":1}]`, 0, 0, "row 1: no time"},
		"odd time":              {`[{"id":"MARK","time":"MARK","amount":1}]`, 0, 0, "row 1: time cannot be read"},
		"no amount":             {`[{"id":"MARK","time":1}]`, 0, 0, "row 1: no amount"},
		"null amount":           {`[{"id":"MARK","time":1,"amount":null}]`, 0, 0, "row 1: no amount"},
		"null row":              {`[null,` + good + `]`, 1, 0, "row 1: null, not an object"},
		"a text":                {`[` + good + `,"MARK"]`, 1, 1, "row 2: not an object"},
	} {
		t.Run(name, func(t *testing.T) {
			var p Page
			require.NoError(t, json.Unmarshal([]byte(tc.body), &p))
			assert.NotNil(t, p.Rows)
			assert.Len(t, p.Rows, tc.rows)
			err := p.Lost()
			if tc.want == "" {
				require.NoError(t, err)

				return
			}
			require.EqualError(t, err, "bank: some rows of the statement cannot be read: "+tc.want)
			require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable)
			var row *monobank.RowError
			require.ErrorAs(t, err, &row)
			assert.Equal(t, tc.index, row.Index)
			require.ErrorIs(t, row, bank.ErrStatementRowsUnreadable)
			assert.Equal(t, err.Error(), row.Error())
		})
	}
	require.Error(t, json.Unmarshal([]byte(`{"id":"MARK"}`), new(Page)), "an object, not an array")
}

// 0 would look like data, so the row goes and an error tells. The other fields
// read as absent.
func TestPage_leaves(t *testing.T) {
	var p Page
	require.NoError(t, json.Unmarshal([]byte(`[{"id":"a","time":3,"amount":1,"hold":"MARK"},{"id":"b","time":2,"amount":1,"balance":"MARK","mcc":"x"},
		{"id":"c","time":1,"amount":{},"description":"MARK"}]`), &p))
	require.Len(t, p.Rows, 1)
	assert.Equal(t, "a", p.Rows[0].ID)
	require.EqualError(t, p.Lost(),
		"bank: some rows of the statement cannot be read: row 2: balance cannot be read; row 3: amount cannot be read")
	require.Len(t, p.Dropped(), 1)
	assert.Equal(t, []string{"[]", "hold"}, p.Dropped()[0].Path)
}

// pageOf decodes a page.
func pageOf(t *testing.T, rows ...string) *Page {
	t.Helper()
	p := new(Page)
	require.NoError(t, json.Unmarshal([]byte("["+strings.Join(rows, ",")+"]"), p))

	return p
}

// An error of a later request does not hide that rows were left out, and the
// result is not one in which only rows are missing.
func TestAll_errorAfterAnUnreadableRow(t *testing.T) {
	to := time.Unix(1_700_000_010, 0)
	calls := 0
	rows, err := All(t.Context(), to.AddDate(0, -2, 0), to, to, func(_, _ time.Time) (*Page, error) {
		if calls++; calls == 1 {
			return pageOf(t, `{"id":"a","time":1700000009,"amount":"x"}`, `{"id":"b","time":1700000008,"amount":1}`), nil
		}

		return nil, assert.AnError
	})
	require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable)
	require.ErrorIs(t, err, assert.AnError)
	_, only := errors.AsType[*monobank.RowError](err)
	assert.False(t, only)
	from := time.Unix(to.Unix()-int64(bank.MaxStatementWindow/time.Second), 0)
	assert.ErrorContains(t, err, ": row 1 of "+from.Format(time.RFC3339)+".."+to.Format(time.RFC3339)+": amount cannot be read", "one of several windows")
	assert.Len(t, rows, 1)
}

// The errors come in the place of their rows, so a caller who stops at one can
// go on from the last row before it. One without a time comes first.
func TestRange_placeOfUnreadableRows(t *testing.T) {
	to := time.Unix(1_700_000_010, 0)
	page := pageOf(t, `{"id":"b","time":1700000008,"amount":1}`, `{"id":"x","time":1700000007,"amount":"x"}`,
		`{"id":"c","time":1700000006,"amount":1}`, `{"id":"a","time":1700000009,"amount":1}`, `null`)
	var got []string
	cont, err := Range(t.Context(), to.Add(-time.Hour), to, to, func(_, _ time.Time) (*Page, error) { return page, nil },
		func(tx bank.Transaction, err error) bool {
			if row, ok := errors.AsType[*monobank.RowError](err); ok {
				assert.Empty(t, tx)
				got = append(got, "row "+strconv.Itoa(row.Index))
			} else {
				require.NoError(t, err)
				got = append(got, tx.ID)
			}

			return true
		})
	require.NoError(t, err)
	assert.True(t, cont)
	assert.Equal(t, []string{"row 4", "a", "b", "row 1", "c"}, got)

	n := 0
	cont, err = Range(t.Context(), to.Add(-time.Hour), to, to, func(_, _ time.Time) (*Page, error) { return page, nil },
		func(bank.Transaction, error) bool { n++; return false })
	require.NoError(t, err)
	assert.False(t, cont)
	assert.Equal(t, 1, n)
}

// One whose time is outside the window that was asked for is reported all the
// same, on either side, and does not move the walk.
func TestRange_unreadableRowOutsideTheWindow(t *testing.T) {
	to := time.Unix(1_700_000_010, 0)
	for name, at := range map[string]int64{"before": 1_600_000_000, "after": 1_800_000_000} {
		page := pageOf(t, `{"id":"a","time":1700000009,"amount":1}`, fmt.Sprintf(`{"id":"x","time":%d,"amount":"x"}`, at))
		rows, err := All(t.Context(), to.Add(-time.Hour), to, to, func(_, _ time.Time) (*Page, error) { return page, nil })
		require.EqualError(t, err, bank.ErrStatementRowsUnreadable.Error()+": row 2: amount cannot be read", name)
		assert.Len(t, rows, 1, name)
	}
}

// A row with a repeated field keeps its time, if that is not the one repeated.
func TestPage_repeatedField(t *testing.T) {
	page := pageOf(t, `{"id":"a","time":1700000009,"amount":1,"Amount":1}`, `{"id":"b","time":1700000009,"time":1700000009,"amount":1}`)
	assert.Empty(t, page.Rows)
	require.Len(t, page.lost, 2)
	assert.True(t, page.lost[0].timed)
	assert.EqualValues(t, 1700000009, page.lost[0].at.Unix())
	assert.False(t, page.lost[1].timed)
	require.EqualError(t, page.lost[0].Err, `field "amount" is repeated`)
}

// Nothing tells what is left of the window then, and the walk would not end.
func TestRange_fullPageWithoutATime(t *testing.T) {
	to := time.Unix(1_700_000_010, 0)
	for _, n := range []int{bank.StatementMaxRows, bank.StatementMaxRows - 1} {
		calls := 0
		_, err := All(t.Context(), to.Add(-time.Hour), to, to, func(_, _ time.Time) (*Page, error) {
			calls++

			return pageOf(t, slices.Repeat([]string{"null"}, n)...), nil
		})
		_, only := errors.AsType[*monobank.RowError](err)
		assert.Equal(t, n < bank.StatementMaxRows, only)
		assert.Equal(t, 1, calls)
		require.Error(t, err)
		require.NotErrorIs(t, err, bank.ErrStatementOverflow, "no second is known to be full")
	}
}

// Whatever rows of a statement cannot be read, the walk gives each of the
// others once, reports every bad one, and ends.
func TestRange_unreadableRowsProperty(t *testing.T) {
	t.Parallel()
	spoil := []string{`{"id":"%s","time":%d,"amount":"x"}`, `{"id":"%s","time":%d}`, `{"id":["%s"],"time":%d,"amount":1}`,
		`{"id":"%s","time":"%d","amount":1}`, `["%s",%d]`}
	paged, untimed := 0, 0
	seeds := 200
	if testing.Short() {
		seeds = 40 // the stress run repeats the test
	}
	for seed := range uint64(seeds) {
		rnd := rand.New(rand.NewPCG(seed, 0x677))
		b := newFakeBank(seed, pageOrder(seed%3))
		s := t0
		for range 3 + rnd.IntN(12) {
			s += 1 + rnd.Int64N(3)
			b.add(s, 1+rnd.IntN(200))
		}
		bad := map[string]string{} // the text of a row by its id
		for _, id := range b.want(t0, s) {
			if rnd.IntN(8) == 0 {
				bad[id] = spoil[rnd.IntN(len(spoil))]
			}
		}
		given, lost := map[string]int{}, 0
		_, err := Range(t.Context(), time.Unix(t0, 0), time.Unix(s, 0), time.Unix(s, 0), func(from, to time.Time) (*Page, error) {
			txs, err := b.fetch(from, to)
			texts := make([]string, len(txs))
			for i, tx := range txs {
				form, isBad := bad[tx.ID]
				if !isBad {
					form = `{"id":"%s","time":%d,"amount":1}`
				}
				texts[i] = fmt.Sprintf(form, tx.ID, tx.Time.Unix())
			}

			return pageOf(t, texts...), err
		}, func(tx bank.Transaction, err error) bool {
			if err != nil {
				lost++
			} else {
				given[tx.ID]++
			}

			return true
		})
		require.NoError(t, err, "seed %d", seed)
		want, timed := map[string]int{}, true
		for _, id := range b.want(t0, s) {
			if form, isBad := bad[id]; !isBad {
				want[id] = 1
			} else if form == spoil[3] || form == spoil[4] {
				timed = false
			}
		}
		require.Equal(t, want, given, "seed %d", seed)
		if timed {
			require.Equal(t, len(bad), lost, "seed %d", seed)
		} else {
			untimed++
			require.GreaterOrEqual(t, lost, len(bad), "seed %d", seed)
		}
		if len(b.requests) > 1 {
			paged++
		}
	}
	assert.Greater(t, paged, seeds/4)
	assert.Greater(t, untimed, seeds/4)
}

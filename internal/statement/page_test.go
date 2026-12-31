package statement

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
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
		body string
		rows int
		want string // a part of the error, "" for none
	}{
		"empty list":              {`[]`, 0, ""},
		"only id, time, amount":   {`[` + good + `]`, 1, ""},
		"zero time and amount":    {`[{"id":"a","time":0,"amount":0}]`, 1, ""},
		"empty id":                {`[{"id":"","time":1,"amount":1}]`, 1, ""},
		"no id":                   {`[` + good + `,{"time":1,"amount":1}]`, 0, "row 2 of 2 of the statement has no id"},
		"null id":                 {`[{"id":null,"time":1,"amount":1}]`, 0, "row 1 of 1 of the statement has no id"},
		"no time":                 {`[{"id":"MARK","amount":1},` + good + `]`, 0, "row 1 of 2 of the statement has no time"},
		"null time":               {`[{"id":"MARK","time":null,"amount":1}]`, 0, "has no time"},
		"no amount":               {`[{"id":"MARK","time":1}]`, 0, "has no amount"},
		"null amount":             {`[{"id":"MARK","time":1,"amount":null}]`, 0, "has no amount"},
		"null row":                {`[null]`, 0, "row 1 of 1 of the statement has no id"},
		"an object, not an array": {`{"id":"MARK"}`, 0, "cannot unmarshal"},
	} {
		t.Run(name, func(t *testing.T) {
			var p Page
			err := json.Unmarshal([]byte(tc.body), &p)
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				assert.NotContains(t, err.Error(), "MARK")
				assert.Nil(t, p.Rows)

				return
			}
			require.NoError(t, err)
			assert.NotNil(t, p.Rows)
			assert.Len(t, p.Rows, tc.rows)
		})
	}
}

// As the client reports it: the row and the field, however long the page is,
// and nothing beside the text of the page's own error.
func TestPage_namesTheRow(t *testing.T) {
	const good = `{"id":"a","time":1554466347,"amount":-95000},`
	many := strings.Repeat(good, 480)
	for row, want := range map[string]string{
		`{"id":["MARK"],"time":1,"amount":1}`: `row 481 of 482 of the statement: field "id" is not text`,
		`{"time":1,"amount":1}`:               "row 481 of 482 of the statement has no id",
		`{"id":"a","amount":1}`:               "row 481 of 482 of the statement has no time",
	} {
		err := jsonfield.Unmarshal([]byte("["+many+row+","+strings.TrimSuffix(good, ",")+"]"), new(Page))
		require.EqualError(t, err, want)
	}
}

// 0 would look like data, so the row goes and an error tells; the walk still
// gets a stand-in for it. The other fields read as absent.
func TestPage_leaves(t *testing.T) {
	var p Page
	require.NoError(t, json.Unmarshal([]byte(`[{"id":"a","time":3,"amount":1,"hold":"MARK"},{"id":"b","time":2,"amount":1,"balance":"MARK","mcc":"x"},
		{"id":"c","time":1,"amount":{},"description":"MARK"}]`), &p))
	require.Len(t, p.Rows, 1)
	assert.Equal(t, "a", p.Rows[0].ID)
	require.EqualError(t, p.Refused(),
		"bank: some rows of the statement cannot be read (2 rows): balance of the row with time 2, amount of the row with time 1")
	require.Len(t, p.Dropped(), 1)
	assert.Equal(t, []string{"[]", "hold"}, p.Dropped()[0].Path)

	require.Len(t, p.All, 3)
	row, ok := standsFor(&p.All[2])
	assert.True(t, ok)
	assert.Equal(t, refusedRow{at: 1, field: "amount"}, row)
	_, ok = standsFor(&p.All[0])
	assert.False(t, ok)

	// No text of an answer can pass for a stand-in.
	require.NoError(t, json.Unmarshal([]byte("[{\"id\":\"a\",\"time\":3,\"amount\":1,\"description\":\"\xffamount\"}]"), &p))
	_, ok = standsFor(&p.All[0])
	assert.False(t, ok)
	assert.NoError(t, p.Refused())
}

// An error of a later request does not hide that rows were left out.
func TestRange_joinsTheRefusalWithAnError(t *testing.T) {
	var p Page
	require.NoError(t, json.Unmarshal([]byte(`[{"id":"a","time":1700000009,"amount":"x"}]`), &p))
	to := time.Unix(1_700_000_010, 0)
	calls := 0
	_, err := Range(t.Context(), to.AddDate(0, -2, 0), to, to, func(_, _ time.Time) (bank.Transactions, error) {
		if calls++; calls == 1 {
			return p.All, nil
		}

		return nil, assert.AnError
	}, func(bank.Transaction) bool { t.Error("no row can be read"); return true })
	require.ErrorIs(t, err, bank.ErrStatementRowsUnreadable)
	require.ErrorIs(t, err, assert.AnError)
}

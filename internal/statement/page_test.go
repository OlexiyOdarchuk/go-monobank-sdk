package statement

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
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

package business_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// epoch.Seconds fails on a JSON null, which encoding/json reads as "set
// nothing" for every other type. time and completedTime of a statement
// row decode null as an unset time, the same as an absent field, and keep
// every other rule. completedTime is the likely one: an operation that is
// still pending has none.
func TestStatementItem_nullTimes(t *testing.T) {
	wires := []struct {
		name    string
		wire    string // the value of the field, or "" for an absent field
		unix    int64
		unset   bool
		wantErr bool
	}{
		{name: "null", wire: `null`, unset: true},
		{name: "absent", wire: ``, unset: true},
		{name: "zero", wire: `0`, unix: 0},
		{name: "seconds", wire: `1719472805`, unix: 1719472805},
		{name: "empty string", wire: `""`, wantErr: true},
		{name: "quoted number", wire: `"1719472805"`, wantErr: true},
		{name: "boolean", wire: `true`, wantErr: true},
	}
	for _, field := range []string{"time", "completedTime"} {
		for _, w := range wires {
			t.Run(field+"/"+w.name, func(t *testing.T) {
				body := `{"id":"op1","amount":12345,"currencyCode":"UAH","status":"DONE"`
				if w.wire != "" {
					body += fmt.Sprintf(`,%q:%s`, field, w.wire)
				}
				body += `}`

				// Alone, and as a row of a list, as the statement returns it.
				var one business.StatementItem
				err := json.Unmarshal([]byte(body), &one)
				var list []business.StatementItem
				listErr := json.Unmarshal([]byte("["+body+"]"), &list)
				if w.wantErr {
					require.Error(t, err)
					require.Error(t, listErr)

					return
				}
				require.NoError(t, err)
				require.NoError(t, listErr)
				require.Len(t, list, 1)

				for _, it := range []business.StatementItem{one, list[0]} {
					got := it.Time
					other := it.CompletedTime
					if field == "completedTime" {
						got, other = other, got
					}
					assert.True(t, other.IsZero(), "the other time is not set")
					if w.unset {
						assert.True(t, got.IsZero(), "an unset time stays the zero time.Time")

						continue
					}
					assert.False(t, got.IsZero())
					assert.Equal(t, w.unix, got.Unix())
				}
			})
		}
	}
}

// A null time must not disturb the rest of the row.
func TestStatementItem_nullTimesKeepOtherFields(t *testing.T) {
	var it business.StatementItem
	require.NoError(t, json.Unmarshal([]byte(
		`{"id":"op1","time":null,"completedTime":null,"description":"salary","amount":12345,`+
			`"currencyCode":"980","status":"PENDING"}`), &it))

	assert.True(t, it.Time.IsZero())
	assert.True(t, it.CompletedTime.IsZero())
	assert.Equal(t, "op1", it.ID)
	assert.Equal(t, "salary", it.Description)
	assert.Equal(t, business.OperationPending, it.Status)
	assert.Equal(t, int64(12345), it.Amount.Minor)
	assert.Equal(t, currency.UAH, it.Amount.Code)
}

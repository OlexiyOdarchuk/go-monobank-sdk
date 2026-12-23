package bank

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// epoch.Seconds fails on a JSON null, which encoding/json reads as "set
// nothing" for every other type. The types that hold one decode null as
// an unset time, the same as an absent field, and keep every other rule.
func TestEpochSecondsFields_null(t *testing.T) {
	const tx = `{"id":"t1","amount":-100,"operationAmount":-100,"currencyCode":980%s}`
	const rate = `{"currencyCodeA":840,"currencyCodeB":980,"rateBuy":41.5,"rateSell":42.1%s}`

	// Each case decodes one wire spelling of the time field into one
	// type and reports the time it got.
	holders := map[string]struct {
		body   string
		field  string
		decode func(body string) (epoch.Seconds, error)
	}{
		"Transaction": {tx, "time", func(body string) (epoch.Seconds, error) {
			var v Transaction
			err := json.Unmarshal([]byte(body), &v)

			return v.Time, err
		}},
		"Transaction in Transactions": {tx, "time", func(body string) (epoch.Seconds, error) {
			var v Transactions
			err := json.Unmarshal([]byte("["+body+"]"), &v)
			if len(v) == 0 {
				return epoch.Seconds{}, err
			}

			return v[0].Time, err
		}},
		"Rate": {rate, "date", func(body string) (epoch.Seconds, error) {
			var v Rate
			err := json.Unmarshal([]byte(body), &v)

			return v.Date, err
		}},
		"Rate in Rates": {rate, "date", func(body string) (epoch.Seconds, error) {
			var v Rates
			err := json.Unmarshal([]byte("["+body+"]"), &v)
			if len(v) == 0 {
				return epoch.Seconds{}, err
			}

			return v[0].Date, err
		}},
	}
	wires := []struct {
		name    string
		wire    string // the field and its value, or "" for an absent field
		unix    int64
		unset   bool
		wantErr bool
	}{
		{name: "null", wire: `null`, unset: true},
		{name: "absent", wire: ``, unset: true},
		{name: "zero", wire: `0`, unix: 0},
		{name: "seconds", wire: `1554466347`, unix: 1554466347},
		{name: "empty string", wire: `""`, wantErr: true},
		{name: "quoted number", wire: `"1554466347"`, wantErr: true},
		{name: "fraction", wire: `1.5`, wantErr: true},
		{name: "boolean", wire: `true`, wantErr: true},
	}
	for typeName, ty := range holders {
		for _, w := range wires {
			t.Run(typeName+"/"+w.name, func(t *testing.T) {
				field := ""
				if w.wire != "" {
					field = `,"` + ty.field + `":` + w.wire
				}
				got, err := ty.decode(fmt.Sprintf(ty.body, field))
				if w.wantErr {
					require.Error(t, err)

					return
				}
				require.NoError(t, err)
				if w.unset {
					assert.True(t, got.IsZero(), "an unset time stays the zero time.Time")

					return
				}
				assert.False(t, got.IsZero())
				assert.Equal(t, w.unix, got.Unix())
			})
		}
	}
}

// A null time must not disturb the rest of the row: the money fields still
// get the currency by the rule on Transaction.
func TestTransaction_UnmarshalJSON_nullTimeKeepsOtherFields(t *testing.T) {
	var tx Transaction
	require.NoError(t, json.Unmarshal([]byte(
		`{"id":"t1","time":null,"description":"coffee","amount":-100,"operationAmount":-100,`+
			`"currencyCode":980,"balance":900,"mcc":5411}`), &tx))

	assert.True(t, tx.Time.IsZero())
	assert.Equal(t, "t1", tx.ID)
	assert.Equal(t, "coffee", tx.Description)
	assert.Equal(t, int32(5411), tx.MCC)
	assert.Equal(t, int64(-100), tx.Amount.Minor)
	assert.Equal(t, currency.UAH, tx.Amount.Code)
	assert.Equal(t, currency.UAH, tx.Balance.Code)
}

func TestRate_UnmarshalJSON_nullDateKeepsOtherFields(t *testing.T) {
	var r Rate
	require.NoError(t, json.Unmarshal([]byte(
		`{"currencyCodeA":840,"currencyCodeB":980,"date":null,"rateBuy":41.5,"rateSell":42.1,"rateCross":0}`), &r))

	assert.True(t, r.Date.IsZero())
	assert.Equal(t, 840, r.CurrencyCodeA)
	assert.Equal(t, 980, r.CurrencyCodeB)
	assert.InDelta(t, 41.5, r.RateBuy, 0)
	assert.InDelta(t, 42.1, r.RateSell, 0)
}

// An error in a decoded value is still an error.
func TestRate_UnmarshalJSON_malformed(t *testing.T) {
	var r Rate
	require.Error(t, json.Unmarshal([]byte(`{not json}`), &r))
}

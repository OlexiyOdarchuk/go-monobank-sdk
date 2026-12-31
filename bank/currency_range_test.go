package bank

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// A code of ISO 4217 is 1 to 999. 0 is no currency, as if none had come;
// another number is no value of the field, like a text in it.
func TestCurrencyCode_range(t *testing.T) {
	codes := map[string]func(*testing.T, string) (currency.Code, error){
		"Account": func(_ *testing.T, code string) (currency.Code, error) {
			var a Account
			err := json.Unmarshal([]byte(`{"id":"MARK","balance":1,"currencyCode":`+code+`}`), &a)
			assert.Equal(t, a.Currency, a.Balance.Code)

			return a.Currency, err
		},
		"Jar": func(_ *testing.T, code string) (currency.Code, error) {
			var j Jar
			err := json.Unmarshal([]byte(`{"id":"MARK","balance":1,"currencyCode":`+code+`}`), &j)
			assert.Equal(t, j.Currency, j.Balance.Code)

			return j.Currency, err
		},
		"Transaction": func(_ *testing.T, code string) (currency.Code, error) {
			var tx Transaction
			err := json.Unmarshal([]byte(`{"id":"MARK","operationAmount":1,"currencyCode":`+code+`}`), &tx)
			assert.Equal(t, tx.Currency, tx.OperationAmount.Code)

			return tx.Currency, err
		},
		"Rates, A": func(t *testing.T, code string) (currency.Code, error) {
			rates, err := answering(t, `[{"currencyCodeA":`+code+`,"currencyCodeB":980}]`).Rates(t.Context())
			if err != nil {
				return 0, err
			}

			return currency.Code(rates[0].CurrencyCodeA), nil
		},
		"Rates, B": func(t *testing.T, code string) (currency.Code, error) {
			rates, err := answering(t, `[{"currencyCodeA":980,"currencyCodeB":`+code+`}]`).Rates(t.Context())
			if err != nil {
				return 0, err
			}

			return currency.Code(rates[0].CurrencyCodeB), nil
		},
	}
	for name, read := range codes {
		for code, want := range map[string]currency.Code{"null": 0, "0": 0, "1": 1, "980": 980, "999": 999} {
			got, err := read(t, code)
			require.NoError(t, err, "%s, %s", name, code)
			assert.Equal(t, want, got, "%s, %s", name, code)
		}
		for _, code := range []string{"-1", "-980", "1000", "65536", "4294968276", "9.5", `"000"`, `"1000"`, `"-1"`, `"+980"`, `""`, "true", "{}"} {
			_, err := read(t, code)
			require.Error(t, err, "%s, %s", name, code)
			assert.NotContains(t, err.Error(), "MARK")
		}
	}
}

// Only the statement is known to send the code as text.
func TestTransaction_currencyText(t *testing.T) {
	for text, want := range map[string]currency.Code{"1": 1, "008": 8, "980": 980, "999": 999} {
		var tx Transaction
		require.NoError(t, json.Unmarshal([]byte(`{"currencyCode":"`+text+`"}`), &tx), text)
		assert.Equal(t, want, tx.Currency, text)
	}
}

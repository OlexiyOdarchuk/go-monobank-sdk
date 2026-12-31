package bank

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

func TestRates_optionalOfAnotherType(t *testing.T) {
	rates, err := answering(t, `[{"currencyCodeA":"840","currencyCodeB":"UAH","date":"x","rateSell":"42.1","rateBuy":41.5,"rateCross":{}},{"currencyCodeA":978,"currencyCodeB":980}]`).
		Rates(t.Context())
	require.NoError(t, err)
	assert.Equal(t, Rates{{CurrencyCodeA: 840, CurrencyCodeB: 980, RateBuy: 41.5}, {CurrencyCodeA: 978, CurrencyCodeB: 980}}, rates)

	// The codes are what tells a row.
	for _, body := range []string{`[{"currencyCodeA":"MARK","currencyCodeB":980}]`, `[{"currencyCodeA":840,"currencyCodeB":{}}]`, `[5]`, `{}`} {
		_, err := answering(t, body).Rates(t.Context())
		require.Error(t, err, body)
		assert.NotContains(t, err.Error(), "MARK")
	}
}

func TestServerKey_timeOfAnotherType(t *testing.T) {
	for _, at := range []string{`"1755509467397"`, `{}`, `1.5`, `true`} {
		key, err := answering(t, `{"serverKeyId":"k",`+samplePubKey+`,"serverTimeMsec":`+at+`}`).ServerKey(t.Context())
		require.NoError(t, err, at)
		assert.True(t, key.ServerTime.IsZero(), at)
	}
	_, err := answering(t, `{"serverKeyId":5,`+samplePubKey+`}`).ServerKey(t.Context())
	require.Error(t, err)
}

func TestCurrencyCode_numberOrText(t *testing.T) {
	for code, want := range map[string]currency.Code{`980`: 980, `"980"`: 980, `"USD"`: 840, `null`: 0} {
		var a Account
		require.NoError(t, json.Unmarshal([]byte(`{"currencyCode":`+code+`,"balance":1,"creditLimit":1}`), &a), code)
		assert.Equal(t, []currency.Code{want, want, want}, []currency.Code{a.Currency, a.Balance.Code, a.CreditLimit.Code}, code)
		var j Jar
		require.NoError(t, json.Unmarshal([]byte(`{"currencyCode":`+code+`,"balance":1,"goal":1}`), &j), code)
		assert.Equal(t, []currency.Code{want, want, want}, []currency.Code{j.Currency, j.Balance.Code, j.Goal.Code}, code)
		var r Rate
		require.NoError(t, json.Unmarshal([]byte(`{"currencyCodeA":`+code+`,"currencyCodeB":`+code+`}`), &r), code)
		assert.Equal(t, []int{int(want), int(want)}, []int{r.CurrencyCodeA, r.CurrencyCodeB}, code)
	}
	for _, code := range []string{`""`, `"MARK"`, `true`, `{}`, `9.5`, `"99999999999"`} {
		err := json.Unmarshal([]byte(`{"currencyCode":`+code+`}`), new(Account))
		require.Error(t, err, code)
		assert.NotContains(t, err.Error(), "MARK")
	}
}

// What webhooks decode stays strict: a broken event goes to OnUnparsed.
func TestTransaction_staysStrict(t *testing.T) {
	for _, field := range []string{
		`"amount":"5"`, `"hold":"no"`, `"description":5`, `"balance":{}`, `"mcc":"x"`, `"currencyCode":"UAH"`, `"time":"x"`, `"counterEdrpou":true`,
	} {
		assert.Error(t, json.Unmarshal([]byte(`{"id":"a",`+field+`}`), new(Transaction)), field)
	}
}

func TestDrainWindow_unsetFrom(t *testing.T) {
	drain := func(from time.Time) (fetched int, err error) {
		cont, err := DrainWindow(from, time.Unix(5, 0), func(time.Time, time.Time) (Transactions, error) {
			fetched++
			return nil, nil
		}, func(Transaction) bool { return true })
		assert.True(t, cont)
		return fetched, err
	}
	for _, from := range []time.Time{{}, time.Unix(-1, 0), time.Unix(0, 0), time.Unix(0, 999_999_999)} {
		fetched, err := drain(from)
		require.ErrorIs(t, err, ErrInvalidTimeRange)
		require.ErrorContains(t, err, "1970-01-01")
		assert.Zero(t, fetched)
	}
	fetched, err := drain(time.Unix(1, 0))
	require.NoError(t, err)
	assert.Equal(t, 1, fetched)
}

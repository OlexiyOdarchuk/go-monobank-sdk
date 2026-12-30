package bank

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

func answering(t *testing.T, body string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	return New(monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
}

// The spec: /bank/currency answers with an array.
func TestRates_null(t *testing.T) {
	rates, err := answering(t, `null`).Rates(context.Background())
	require.ErrorIs(t, err, monobank.ErrEmptyResponse)
	assert.Nil(t, rates)

	rates, err = answering(t, `[]`).Rates(context.Background())
	require.NoError(t, err)
	assert.Empty(t, rates)
}

const samplePubKey = `"serverPubKey":"BNDZP+AGoRC+ER1plDSUCHOw2/aBNIocmD2gS/v34/b0iQ1HBo+oS3/f402e3OXA5uCxakSjuxGMP6X0XP9VIUk="`

// A key is told by its id: X-Key-Id of a webhook is compared with it.
func TestServerKey_withoutID(t *testing.T) {
	for name, id := range map[string]string{
		"absent": ``, "null": `"serverKeyId":null,`, "empty": `"serverKeyId":"",`, "blank": `"serverKeyId":" \t",`,
	} {
		t.Run(name, func(t *testing.T) {
			key, err := answering(t, `{`+id+samplePubKey+`,"serverTimeMsec":1755509467397}`).ServerKey(context.Background())
			require.ErrorIs(t, err, monobank.ErrEmptyResponse)
			assert.ErrorContains(t, err, "serverKeyId")
			assert.Nil(t, key)
		})
	}
}

// Without the server time the key is still good. The time is then unset,
// not 1970.
func TestServerKey_withoutTime(t *testing.T) {
	for _, tail := range []string{``, `,"serverTimeMsec":null`} {
		key, err := answering(t, `{"serverKeyId":"k",`+samplePubKey+tail+`}`).ServerKey(context.Background())
		require.NoError(t, err)
		assert.Equal(t, "k", key.ID)
		assert.True(t, key.ServerTime.IsZero())
	}
}

func TestJar_HasBalance(t *testing.T) {
	for name, tc := range map[string]struct {
		field string
		has   bool
		minor int64
	}{
		"sent":   {`,"balance":1000000`, true, 1000000},
		"zero":   {`,"balance":0`, true, 0},
		"absent": {``, false, 0},
		"null":   {`,"balance":null`, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			var j Jar
			require.NoError(t, json.Unmarshal([]byte(`{"id":"j","currencyCode":980,"goal":10000000`+tc.field+`}`), &j))
			assert.Equal(t, tc.has, j.HasBalance)
			assert.Equal(t, tc.minor, j.Balance.Minor)
			assert.Equal(t, currency.UAH, j.Balance.Code)
			assert.EqualValues(t, 10000000, j.Goal.Minor)
			shown := false
			for _, a := range j.LogValue().Group() {
				shown = shown || a.Key == "balance"
			}
			assert.Equal(t, tc.has, shown, "a balance that was not sent is not logged as 0")
		})
	}
}

// The spec types counterEdrpou as a string; corp-api shows the same field
// as a number. Codes may come as text or as numbers.
func TestTransaction_textOrNumber(t *testing.T) {
	for name, tc := range map[string]struct{ body, edrpou string }{
		"as in the spec": {`{"counterEdrpou":"3096889974","mcc":7997,"originalMcc":7998,"currencyCode":980}`, "3096889974"},
		"the other way":  {`{"counterEdrpou":3096889974,"mcc":"7997","originalMcc":"7998","currencyCode":"980"}`, "3096889974"},
		"leading zero":   {`{"counterEdrpou":"0012345678","mcc":7997,"originalMcc":7998,"currencyCode":980}`, "0012345678"},
		"null edrpou":    {`{"counterEdrpou":null,"mcc":7997,"originalMcc":7998,"currencyCode":980}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var tx Transaction
			require.NoError(t, json.Unmarshal([]byte(tc.body), &tx))
			assert.Equal(t, tc.edrpou, tx.EDRPOU)
			assert.EqualValues(t, 7997, tx.MCC)
			assert.EqualValues(t, 7998, tx.OriginalMCC)
			assert.Equal(t, currency.UAH, tx.Currency)
			assert.Equal(t, currency.UAH, tx.OperationAmount.Code)
		})
	}
	var tx Transaction
	require.NoError(t, json.Unmarshal([]byte(`{"mcc":null,"originalMcc":null,"currencyCode":null}`), &tx))
	assert.Zero(t, tx)

	for _, body := range []string{
		`{"currencyCode":"MARK"}`, `{"currencyCode":""}`, `{"mcc":"MARK"}`, `{"mcc":7997.5}`, `{"mcc":true}`,
		`{"originalMcc":"99999999999"}`, `{"mcc":2147483648}`, `{"counterEdrpou":{"a":"MARK"}}`, `{"counterEdrpou":true}`,
	} {
		err := json.Unmarshal([]byte(body), &tx)
		require.Error(t, err, body)
		assert.NotContains(t, err.Error(), "MARK")
	}
}

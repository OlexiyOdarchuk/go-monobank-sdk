package business

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An account without a currency code cannot be used, and a number outside 1 to
// 999 is none.
func TestAccounts_currencyRange(t *testing.T) {
	for code, want := range map[string]int{"1": 1, "999": 999, "0": 0, "1000": 0, "-1": 0} {
		row := `{"iban":"UA-MARK","currency":` + code + `,"balance":1}`
		account, err := clientAnswering(t, row).Account(t.Context(), "UA293220010000026000000000001")
		list, listErr := clientAnswering(t, `[`+row+`]`).Accounts(t.Context())
		if want == 0 {
			require.ErrorContains(t, err, "currency", code)
			require.ErrorContains(t, listErr, "currency", code)
			assert.NotContains(t, err.Error(), "MARK")
			assert.Nil(t, account, code)
			assert.Empty(t, list, code)

			continue
		}
		require.NoError(t, err, code)
		require.NoError(t, listErr, code)
		assert.Equal(t, want, account.Currency, code)
		assert.Equal(t, want, list[0].Currency, code)
	}
}

// A number outside the range names no currency, so the event is not a payment
// for the application. A name that the SDK does not know may be a new one.
func TestWebhookPayment_currencyRange(t *testing.T) {
	body := func(code string) string {
		return `{"payment":{"id":"p","time":1,"amount":1,"currencyCode":"` + code + `","reverse":false,"status":"DONE"}}`
	}
	for _, code := range []string{"UAH", "980", "1", "008", "999", "QQQ"} {
		assert.Equal(t, code, whRead(t, body(code)).CurrencyCode)
	}
	for _, code := range []string{"0", "000", "1000", "4294968276", "99999999999999999999", "-1", "-980", "+980"} {
		assert.Equal(t, "payment.currencyCode: an integer out of range", whRefused(t, body(code)).Reason, code)
	}
}

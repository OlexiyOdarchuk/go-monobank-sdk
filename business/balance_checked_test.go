package business_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// B6: the balance is a decimal on the wire. The checked conversion
// gives its exact minor units or an error, never a rounded or guessed
// amount.
func TestBalanceMoneyChecked(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wire     string // the JSON number as the bank sends it
		currency int
		want     int64
		wantErr  error // nil for success; errAny for an error without a sentinel
	}{
		{"UAH", "1234.56", 980, 123456, nil},
		{"tenth", "0.1", 980, 10, nil},
		{"negative", "-12.5", 980, -1250, nil},
		{"zero", "0", 980, 0, nil},
		{"JPY whole", "1234", 392, 1234, nil},
		{"BHD three decimals", "1.234", 48, 1234, nil},
		{"largest exact", "45035996273704.95", 980, 4503599627370495, nil},
		{"more fraction digits than UAH", "1.005", 980, 0, errAny},
		{"fraction on JPY", "1234.5", 392, 0, errAny},
		{"past float64 exactness", "92233720368547.75", 980, 0, money.ErrOverflow},
		{"past int64", "1e300", 980, 0, money.ErrOverflow},
		{"currency 0", "12.34", 0, 0, business.ErrUnknownCurrency},
		{"currency without a minor unit (XXX)", "12.34", 999, 0, business.ErrUnknownCurrency},
		{"VND no decimals", "1234", 704, 1234, nil},
		{"fraction on VND", "1234.5", 704, 0, errAny},
		{"KWD three decimals", "1.234", 414, 1234, nil},
		{"more fraction digits than KWD", "1.2345", 414, 0, errAny},
		{"IQD three decimals", "1.234", 368, 1234, nil},
		{"CLF four decimals", "1.2345", 990, 12345, nil},
		{"two decimals without a constant (SEK)", "1234.56", 752, 123456, nil},
		{"withdrawn currency (HRK)", "12.34", 191, 1234, nil},
		{"currency unknown to the SDK", "12.34", 7777, 0, business.ErrUnknownCurrency},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var a business.Account
			require.NoError(t, json.Unmarshal(
				[]byte(`{"iban":"UA1","currency":`+strconv.Itoa(tc.currency)+`,"balance":`+tc.wire+`}`), &a))
			var p business.BalancePoint
			require.NoError(t, json.Unmarshal([]byte(`{"date":"2026-01-15","balance":`+tc.wire+`}`), &p))

			got, err := a.BalanceMoneyChecked()
			gotPoint, errPoint := p.MoneyChecked(currency.Code(tc.currency))
			switch tc.wantErr {
			case nil:
				require.NoError(t, err)
				require.NoError(t, errPoint)
				assert.Equal(t, money.New(tc.want, currency.Code(tc.currency)), got)
				assert.Equal(t, got, gotPoint)
			case errAny:
				assert.Error(t, err)
				assert.Error(t, errPoint)
			default:
				assert.ErrorIs(t, err, tc.wantErr)
				assert.ErrorIs(t, errPoint, tc.wantErr)
			}
		})
	}
}

// These are in ISO 4217 List One with no minor unit, so a balance in
// them cannot be scaled.
func TestBalanceMoneyChecked_noMinorUnit(t *testing.T) {
	for _, name := range []string{
		"XAG", "XAU", "XBA", "XBB", "XBC", "XBD", "XDR",
		"XPD", "XPT", "XSU", "XTS", "XUA", "XXX",
	} {
		code, ok := currency.FromAlpha3(name)
		require.True(t, ok, name)

		_, err := business.Account{Currency: int(code), Balance: 12}.BalanceMoneyChecked()
		assert.ErrorIs(t, err, business.ErrUnknownCurrency, name)
		_, err = business.BalancePoint{Balance: 12}.MoneyChecked(code)
		assert.ErrorIs(t, err, business.ErrUnknownCurrency, name)
	}
}

func TestBalanceMoneyChecked_notANumber(t *testing.T) {
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err := business.Account{Currency: 980, Balance: f}.BalanceMoneyChecked()
		assert.Error(t, err, f)
		_, err = business.BalancePoint{Balance: f}.MoneyChecked(currency.UAH)
		assert.Error(t, err, f)
	}
}

// The account endpoint end to end: the balance from the wire converts
// exactly.
func TestAccount_BalanceMoneyChecked_fromServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"iban":"UA1","currency":980,"balance":1234.56}`))
	}))
	t.Cleanup(srv.Close)
	cli := business.New("t", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))

	acc, err := cli.Account(context.Background(), "UA293220010000026000000000001")
	require.NoError(t, err)
	m, err := acc.BalanceMoneyChecked()
	require.NoError(t, err)
	assert.Equal(t, money.New(123456, currency.UAH), m)
}

var errAny = errorString("any error")

type errorString string

func (e errorString) Error() string { return string(e) }

package acquiring_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// The card of the examples in the docs.
const (
	docsPAN = "4242424242424242"
	docsExp = "0642"
	docsCVV = "123"
)

// docsCard is what the spec requires of payment-direct.
func docsCard() acquiring.CardData {
	return acquiring.CardData{PAN: docsPAN, Exp: docsExp, CVV: docsCVV}
}

func docsSyncCard() *acquiring.SyncCardData {
	return &acquiring.SyncCardData{PAN: docsPAN, Type: acquiring.FPAN, Exp: docsExp, EciIndicator: "02"}
}

func applePay() *acquiring.ApplePayPayload {
	return &acquiring.ApplePayPayload{Token: "t", Exp: docsExp, EciIndicator: "02"}
}

type cardValue struct {
	value string
	ok    bool
}

var (
	numbers = []cardValue{
		{docsPAN, true},
		{"4242424242424243", true}, // the docs ask for the check digit only in test mode
		{strings.Repeat("4", 12), true},
		{strings.Repeat("4", 19), true},
		{"", false},
		{" ", false},
		{strings.Repeat("4", 11), false},
		{strings.Repeat("4", 20), false},
		{"4242 4242 4242 4242", false},
		{"4242-4242-4242-4242", false},
		{docsPAN + " ", false},
		{"424242******4242", false},
		{"424242424242424٤", false}, // a digit, but not of ASCII
	}
	// "mmyy" in the docs, nowhere MM/YY.
	expiries = []cardValue{
		{docsExp, true},
		{"0142", true},
		{"1226", true},
		{"0120", true}, // expired: that is for the bank to say
		{"0100", true},
		{"0042", false},
		{"1342", false},
		{"9942", false},
		{"", false},
		{"642", false},
		{"06/42", false},
		{"062042", false},
		{"06 2", false},
		{"0a42", false},
		{"+142", false},
		{"0٦2", false},
	}
	// The docs say that any works in test mode, and call it 3 digits elsewhere.
	codes = []cardValue{
		{docsCVV, true},
		{"000", true},
		{"1234", true},
		{"12", false},
		{"12345", false},
		{"12a", false},
		{"12 ", false},
		{"12٣", false},
	}
	// "02" in the docs, which require the field and say nothing more of its form.
	indicators = []cardValue{
		{"02", true},
		{"5", true},
		{"000", true},
		{"", true}, // whether it may be absent is for the bank to say
		{docsExp, false},
		{"06/42", false},
		{" ", false},
		{"2 ", false},
		{"-2", false},
		{"0x", false},
		{"0٢", false},
	}
)

// cardCheck sends nothing if ok is false. The error names field and never value.
func cardCheck(t *testing.T, v cardValue, field string, call func(*acquiring.Client) error) {
	t.Helper()
	c, n := countingClient(t)
	err := call(c)
	if v.ok {
		require.NoError(t, err, "%q", v.value)
		assert.EqualValues(t, 1, n.Load(), "%q", v.value)

		return
	}
	require.ErrorIs(t, err, acquiring.ErrInvalidRequest, "%q", v.value)
	assert.Zero(t, n.Load(), "%q", v.value)
	assert.ErrorContains(t, err, field)
	if strings.TrimSpace(v.value) != "" {
		assert.NotContains(t, err.Error(), v.value)
	}
}

func TestPaymentDirect_cardData(t *testing.T) {
	check := func(v cardValue, field string, set func(*acquiring.CardData)) {
		t.Helper()
		in := &acquiring.PaymentDirectRequest{Amount: 1, CardData: docsCard()}
		set(&in.CardData)
		cardCheck(t, v, "PaymentDirectRequest.CardData."+field, func(c *acquiring.Client) error {
			return errOf(c.PaymentDirect(t.Context(), in))
		})
	}
	for _, v := range numbers {
		check(v, "PAN", func(d *acquiring.CardData) { d.PAN = v.value })
	}
	for _, v := range expiries {
		check(v, "Exp", func(d *acquiring.CardData) { d.Exp = v.value })
	}
	for _, v := range append(codes, cardValue{"", false}) {
		check(v, "CVV", func(d *acquiring.CardData) { d.CVV = v.value })
	}
}

func TestSyncPayment_cardData(t *testing.T) {
	check := func(v cardValue, field string, set func(*acquiring.SyncPaymentRequest)) {
		t.Helper()
		in := &acquiring.SyncPaymentRequest{Amount: 1, Currency: currency.UAH}
		set(in)
		cardCheck(t, v, "SyncPaymentRequest."+field, func(c *acquiring.Client) error {
			return errOf(c.SyncPayment(t.Context(), in))
		})
	}
	card := func(pan, exp, cvv string) func(*acquiring.SyncPaymentRequest) {
		return func(in *acquiring.SyncPaymentRequest) {
			in.CardData = &acquiring.SyncCardData{PAN: pan, Type: acquiring.DPAN, Exp: exp, CVV: cvv, EciIndicator: "02"}
		}
	}
	for _, v := range numbers {
		check(v, "CardData.PAN", card(v.value, docsExp, ""))
	}
	for _, v := range expiries {
		check(v, "CardData.Exp", card(docsPAN, v.value, ""))
		check(v, "ApplePay.Exp", func(in *acquiring.SyncPaymentRequest) {
			in.ApplePay = &acquiring.ApplePayPayload{Token: "t", Exp: v.value}
		})
		check(v, "GooglePay.Exp", func(in *acquiring.SyncPaymentRequest) {
			in.GooglePay = &acquiring.GooglePayPayload{Token: "t", Exp: v.value}
		})
	}
	for _, v := range indicators {
		check(v, "CardData.EciIndicator", func(in *acquiring.SyncPaymentRequest) {
			in.CardData = docsSyncCard()
			in.CardData.EciIndicator = v.value
		})
		check(v, "ApplePay.EciIndicator", func(in *acquiring.SyncPaymentRequest) {
			in.ApplePay = &acquiring.ApplePayPayload{Token: "t", Exp: docsExp, EciIndicator: v.value}
		})
		check(v, "GooglePay.EciIndicator", func(in *acquiring.SyncPaymentRequest) {
			in.GooglePay = &acquiring.GooglePayPayload{Token: "t", Exp: docsExp, EciIndicator: v.value}
		})
	}
	// The spec does not require the CVV here.
	for _, v := range append(codes, cardValue{"", true}) {
		check(v, "CardData.CVV", card(docsPAN, docsExp, v.value))
	}
}

// Values in each other's place are the mistake that sends a card number where
// it does not belong.
func TestPaymentDirect_cardDataInTheWrongOrder(t *testing.T) {
	for _, d := range []acquiring.CardData{
		{PAN: docsExp, Exp: docsPAN, CVV: docsCVV},
		{PAN: docsPAN, Exp: docsCVV, CVV: docsExp},
		{PAN: docsCVV, Exp: docsExp, CVV: docsPAN},
	} {
		c, n := countingClient(t)
		_, err := c.PaymentDirect(t.Context(), &acquiring.PaymentDirectRequest{Amount: 1, CardData: d})
		require.ErrorIs(t, err, acquiring.ErrInvalidRequest)
		assert.Zero(t, n.Load())
		for _, value := range []string{docsPAN, docsExp, docsCVV} {
			assert.NotContains(t, err.Error(), value)
		}
	}
}

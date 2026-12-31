package acquiring_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
)

// orderDataCalls are the calls whose spec schema (v2412) takes the whole
// MerchantPaymInfoItem, each valid apart from the given order data.
var orderDataCalls = map[string]func(*acquiring.Client, *acquiring.MerchantPaymInfo) error{
	"CreateInvoice": func(c *acquiring.Client, info *acquiring.MerchantPaymInfo) error {
		return errOf(c.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{
			Amount: 4200, MerchantPaymInfo: info,
		}))
	},
	"PaymentDirect": func(c *acquiring.Client, info *acquiring.MerchantPaymInfo) error {
		return errOf(c.PaymentDirect(context.Background(), &acquiring.PaymentDirectRequest{
			Amount: 4200, MerchantPaymInfo: info,
			CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
		}))
	},
	"WalletPayment": func(c *acquiring.Client, info *acquiring.MerchantPaymInfo) error {
		return errOf(c.WalletPayment(context.Background(), &acquiring.WalletPaymentRequest{
			CardToken: "tok", Amount: 4200, Currency: currency.UAH,
			InitiationKind: acquiring.InitMerchant, MerchantPaymInfo: info,
		}))
	},
}

// requireRefused checks that call fails with want and sends nothing, and
// returns the error text.
func requireRefused(t *testing.T, want error, call func(*acquiring.Client) error) string {
	t.Helper()
	cli, n := countingClient(t)
	err := call(cli)
	require.ErrorIs(t, err, want)
	assert.Equal(t, int32(0), n.Load(), "requests sent")

	return err.Error()
}

// requireSent checks that call succeeds with exactly one request.
func requireSent(t *testing.T, call func(*acquiring.Client) error) {
	t.Helper()
	cli, n := countingClient(t)
	require.NoError(t, call(cli))
	assert.Equal(t, int32(1), n.Load(), "requests sent")
}

func metadataOf(entries int) map[string]string {
	m := make(map[string]string, entries)
	for i := range entries {
		m[fmt.Sprintf("key%d", i)] = "secret-value"
	}

	return m
}

// Spec: "Для значення `verification` обов'язково передавати
// `saveCardData.saveCard: true`".
func TestCreateInvoice_verificationNeedsSaveCard(t *testing.T) {
	cases := []struct {
		name        string
		paymentType acquiring.PaymentType
		amount      int64
		save        *acquiring.SaveCardData
		sent        bool
	}{
		{"verification/no saveCardData", acquiring.PaymentVerification, 0, nil, false},
		{"verification/saveCard false", acquiring.PaymentVerification, 0, &acquiring.SaveCardData{WalletID: "wallet-1"}, false},
		{"verification/saveCard true", acquiring.PaymentVerification, 0, &acquiring.SaveCardData{SaveCard: true}, true},
		{"a string of the same value", acquiring.PaymentType("verification"), 0, nil, false},
		{"other types need none/empty", "", 100, nil, true},
		{"other types need none/debit", acquiring.PaymentDebit, 100, nil, true},
		{"other types need none/hold", acquiring.PaymentHold, 100, &acquiring.SaveCardData{}, true},
		{"other types need none/unknown", acquiring.PaymentType("future"), 0, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call := func(c *acquiring.Client) error {
				return errOf(c.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{
					Amount: tc.amount, PaymentType: tc.paymentType, SaveCardData: tc.save,
				}))
			}
			if tc.sent {
				requireSent(t, call)
				return
			}
			text := requireRefused(t, acquiring.ErrSaveCardRequired, call)
			assert.Contains(t, text, "SaveCardData.SaveCard", "the message names the field")
			assert.NotContains(t, text, "wallet-1")
		})
	}
}

// Spec: "це поле обовʼязкове при `initiationKind=client`".
func TestPaymentDirect_clientNeedsRedirectURL(t *testing.T) {
	const url = "https://example.com/result"
	cases := []struct {
		name string
		kind acquiring.InitiationKind
		url  string
		sent bool
	}{
		{"client/missing", acquiring.InitClient, "", false},
		{"client/spaces", acquiring.InitClient, "  ", false},
		{"client/tab and newlines", acquiring.InitClient, "\t\r\n", false},
		{"client/no-break space", acquiring.InitClient, "\u00a0\u2003", false},
		{"client/set", acquiring.InitClient, url, true},
		{"a string of the same value", acquiring.InitiationKind("client"), "", false},
		{"merchant/missing", acquiring.InitMerchant, "", true},
		{"empty/missing", "", "", true},
		{"unknown/missing", acquiring.InitiationKind("future"), "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call := func(c *acquiring.Client) error {
				return errOf(c.PaymentDirect(context.Background(), &acquiring.PaymentDirectRequest{
					Amount: 4200, InitiationKind: tc.kind, RedirectURL: tc.url,
					CardData: acquiring.CardData{PAN: "4242424242424242", Exp: "0642", CVV: "123"},
				}))
			}
			if tc.sent {
				requireSent(t, call)
				return
			}
			text := requireRefused(t, acquiring.ErrEmptyRedirectURL, call)
			assert.Contains(t, text, "RedirectURL")
		})
	}
}

// The wallet payment schema ties redirectUrl to 3DS, not to
// initiationKind, so nothing requires it there.
func TestWalletPayment_clientWithoutRedirectURLSent(t *testing.T) {
	requireSent(t, func(c *acquiring.Client) error {
		return errOf(c.WalletPayment(context.Background(), &acquiring.WalletPaymentRequest{
			CardToken: "tok", Amount: 4200, Currency: currency.UAH, InitiationKind: acquiring.InitClient,
		}))
	})
}

// Spec: destination and comment have maxLength 280, which JSON Schema
// counts in Unicode code points.
func TestOrderData_textLength(t *testing.T) {
	texts := []struct {
		name string
		text string
		ok   bool
	}{
		{"empty", "", true},
		{"280 ASCII", strings.Repeat("a", 280), true},
		{"281 ASCII", strings.Repeat("a", 281), false},
		{"280 Cyrillic, 560 bytes", strings.Repeat("ї", 280), true},
		{"281 Cyrillic", strings.Repeat("ї", 281), false},
		// One emoji is two UTF-16 units and four bytes, but one code point.
		{"280 emoji", strings.Repeat("\U0001F600", 280), true},
		{"281 emoji", strings.Repeat("\U0001F600", 281), false},
		// A combining accent is a code point of its own.
		{"140 letters with accents", strings.Repeat("e\u0301", 140), true},
		{"140 letters with accents and one more", strings.Repeat("e\u0301", 140) + "e", false},
		// Spaces count: the text is sent as it is.
		{"280 and a trailing space", strings.Repeat("a", 280) + " ", false},
	}
	fields := []struct {
		name string
		want error
		info func(string) *acquiring.MerchantPaymInfo
	}{
		{"Destination", acquiring.ErrDestinationTooLong,
			func(s string) *acquiring.MerchantPaymInfo { return &acquiring.MerchantPaymInfo{Destination: s} }},
		{"Comment", acquiring.ErrCommentTooLong,
			func(s string) *acquiring.MerchantPaymInfo { return &acquiring.MerchantPaymInfo{Comment: s} }},
	}
	for name, call := range orderDataCalls {
		for _, f := range fields {
			for _, tc := range texts {
				t.Run(name+"/"+f.name+"/"+tc.name, func(t *testing.T) {
					send := func(c *acquiring.Client) error { return call(c, f.info(tc.text)) }
					if tc.ok {
						requireSent(t, send)
						return
					}
					text := requireRefused(t, f.want, send)
					assert.Contains(t, text, f.name, "the message names the field")
					assert.NotContains(t, text, tc.text)
				})
			}
		}
	}
}

// Reference has no limit in the spec.
func TestOrderData_longReferenceSent(t *testing.T) {
	for name, call := range orderDataCalls {
		t.Run(name, func(t *testing.T) {
			requireSent(t, func(c *acquiring.Client) error {
				return call(c, &acquiring.MerchantPaymInfo{Reference: strings.Repeat("r", 300)})
			})
		})
	}
}

// Spec: metadata has maxItems 10.
func TestOrderData_metadataEntries(t *testing.T) {
	for name, call := range orderDataCalls {
		for _, entries := range []int{0, 1, 10} {
			t.Run(fmt.Sprintf("%s/%d", name, entries), func(t *testing.T) {
				requireSent(t, func(c *acquiring.Client) error {
					return call(c, &acquiring.MerchantPaymInfo{Metadata: metadataOf(entries)})
				})
			})
		}
		t.Run(name+"/11", func(t *testing.T) {
			text := requireRefused(t, acquiring.ErrTooManyMetadata, func(c *acquiring.Client) error {
				return call(c, &acquiring.MerchantPaymInfo{Metadata: metadataOf(11)})
			})
			assert.Contains(t, text, "Metadata")
			assert.NotContains(t, text, "secret-value")
			assert.NotContains(t, text, "key1")
		})
	}
}

// discountCases follow the spec: value has minimum 0.01 and multipleOf
// 0.01, and "mode = VALUE" is a whole number of kopiykas.
var discountCases = []struct {
	value                     float64
	percent, kopiykas, future bool // whether the value is sent in each mode
}{
	{0.01, true, false, true},
	{0.02, true, false, true},
	{0.1, true, false, true},
	{0.29, true, false, true}, // 0.29*100 is 28.999999999999996 in binary
	{0.57, true, false, true}, // 0.57*100 is 56.99999999999999
	{1.1, true, false, true},
	{4.35, true, false, true}, // 4.35*100 is 434.99999999999994
	{10.5, true, false, true},
	{99.99, true, false, true},
	{1, true, true, true},
	{10, true, true, true},
	{300, true, true, true},
	{300.5, true, false, true},
	{1000000000, true, true, true},
	{123456789012.34, true, false, true},
	{1e21, true, true, true}, // encoding/json writes it with an exponent

	{0, false, false, false},
	{math.Copysign(0, -1), false, false, false},
	{0.009, false, false, false},
	{0.0099999, false, false, false},
	{math.Nextafter(0.01, 0), false, false, false},
	{math.Nextafter(0.01, 1), false, false, false},
	{1e-7, false, false, false},
	{0.015, false, false, false},
	{0.011, false, false, false},
	{10.555, false, false, false},
	{300.001, false, false, false},
	{-1, false, false, false},
	{-0.01, false, false, false},
	{math.NaN(), false, false, false},
	{math.Inf(1), false, false, false},
	{math.Inf(-1), false, false, false},
}

func TestOrderData_discountValue(t *testing.T) {
	const index = "[1]" // the wrong discount comes second, after a valid one
	valid := acquiring.Adjustment{Type: acquiring.AdjustmentDiscount, Mode: acquiring.AdjustmentPercent, Value: 5}
	places := []struct {
		name string
		info func(acquiring.Adjustment) *acquiring.MerchantPaymInfo
	}{
		{"MerchantPaymInfo.Discounts" + index, func(a acquiring.Adjustment) *acquiring.MerchantPaymInfo {
			return &acquiring.MerchantPaymInfo{Discounts: []acquiring.Adjustment{valid, a}}
		}},
		{"MerchantPaymInfo.BasketOrder[2].Discounts" + index, func(a acquiring.Adjustment) *acquiring.MerchantPaymInfo {
			line := acquiring.BasketItem{Name: "Кава", Code: "SKU-1", Qty: 1, Sum: 4200}
			last := line
			last.Discounts = []acquiring.Adjustment{valid, a}

			return &acquiring.MerchantPaymInfo{BasketOrder: []acquiring.BasketItem{line, line, last}}
		}},
	}
	for name, call := range orderDataCalls {
		for _, place := range places {
			for _, tc := range discountCases {
				for mode, sent := range map[acquiring.AdjustmentMode]bool{
					acquiring.AdjustmentPercent:        tc.percent,
					acquiring.AdjustmentValue:          tc.kopiykas,
					acquiring.AdjustmentMode("FUTURE"): tc.future,
				} {
					for _, kind := range []acquiring.AdjustmentType{acquiring.AdjustmentDiscount, acquiring.AdjustmentExtraCharge} {
						t.Run(fmt.Sprintf("%s/%s/%s/%s/%v", name, place.name, mode, kind, tc.value), func(t *testing.T) {
							send := func(c *acquiring.Client) error {
								return call(c, place.info(acquiring.Adjustment{Type: kind, Mode: mode, Value: tc.value}))
							}
							if sent {
								requireSent(t, send)
								return
							}
							text := requireRefused(t, acquiring.ErrInvalidDiscount, send)
							assert.Contains(t, text, place.name+".Value", "the message names the field")
						})
					}
				}
			}
		}
	}
}

// The two discount rules have texts of their own, without the value.
func TestOrderData_discountTexts(t *testing.T) {
	for _, tc := range []struct {
		value float64
		mode  acquiring.AdjustmentMode
		want  string
	}{
		{777.777, acquiring.AdjustmentValue, "acquiring: invalid discount: MerchantPaymInfo.Discounts[0].Value must be at least 0.01 with at most two decimals"},
		{777.77, acquiring.AdjustmentValue, "acquiring: invalid discount: MerchantPaymInfo.Discounts[0].Value must be a whole number of kopiykas when Mode is VALUE"},
	} {
		text := requireRefused(t, acquiring.ErrInvalidDiscount, func(c *acquiring.Client) error {
			return orderDataCalls["CreateInvoice"](c, &acquiring.MerchantPaymInfo{
				Discounts: []acquiring.Adjustment{{Mode: tc.mode, Value: tc.value}},
			})
		})
		assert.Equal(t, tc.want, text)
	}
}

// The checks look at the order data and leave it as the caller wrote it.
func TestOrderData_atTheLimitsSentUnchanged(t *testing.T) {
	cli, body := captureBody(t, "/api/merchant/invoice/create", `{"invoiceId":"i1","pageUrl":"https://pay/x"}`)
	destination, comment := strings.Repeat("ї", 280), " "+strings.Repeat("a", 278)+" "

	_, err := cli.CreateInvoice(context.Background(), &acquiring.CreateInvoiceRequest{
		Amount: 4200,
		MerchantPaymInfo: &acquiring.MerchantPaymInfo{
			Destination: destination, Comment: comment, Metadata: metadataOf(10),
			Discounts: []acquiring.Adjustment{{Type: acquiring.AdjustmentDiscount, Mode: acquiring.AdjustmentPercent, Value: 10.55}},
		},
	})
	require.NoError(t, err)

	var sent struct {
		Info struct {
			Destination string
			Comment     string
			Metadata    map[string]string
			Discounts   []struct{ Value json.Number }
		} `json:"merchantPaymInfo"`
	}
	require.NoError(t, json.Unmarshal([]byte(*body), &sent))
	assert.Equal(t, destination, sent.Info.Destination)
	assert.Equal(t, comment, sent.Info.Comment)
	assert.Equal(t, metadataOf(10), sent.Info.Metadata)
	require.Len(t, sent.Info.Discounts, 1)
	assert.Equal(t, json.Number("10.55"), sent.Info.Discounts[0].Value)
}

// step is one fault of a request and the error it gives while it is the
// first one left.
type step struct {
	want error
	fix  func()
}

// requireOrder checks that the faults are reported in the given order: each
// is fixed once it has been reported, and in the end the request is sent.
func requireOrder(t *testing.T, call func(*acquiring.Client) error, steps []step) {
	t.Helper()
	cli, n := countingClient(t, acquiring.WithMode(acquiring.ModeTest))
	for i, s := range steps {
		require.ErrorIs(t, call(cli), s.want, "step %d", i)
		require.Equal(t, int32(0), n.Load(), "requests sent")
		s.fix()
	}
	require.NoError(t, call(cli))
	assert.Equal(t, int32(1), n.Load(), "requests sent")
}

// wrongOrderData returns order data that breaks every rule, and the
// steps that repair it in the documented order.
func wrongOrderData() (*acquiring.MerchantPaymInfo, step, []step) {
	bad := func() []acquiring.Adjustment { return []acquiring.Adjustment{{Mode: acquiring.AdjustmentPercent}} }
	info := &acquiring.MerchantPaymInfo{
		Destination: strings.Repeat("d", 281),
		Comment:     strings.Repeat("c", 281),
		Metadata:    metadataOf(11),
		Discounts:   bad(),
		BasketOrder: []acquiring.BasketItem{{Name: "n", Code: "c", Qty: 1, Sum: 1, SplitReceiverID: "sr_1", Discounts: bad()}},
	}
	split := step{acquiring.ErrTestMode, func() { info.BasketOrder[0].SplitReceiverID = "" }}

	return info, split, []step{
		{acquiring.ErrDestinationTooLong, func() { info.Destination = "" }},
		{acquiring.ErrCommentTooLong, func() { info.Comment = "" }},
		{acquiring.ErrTooManyMetadata, func() { info.Metadata = nil }},
		{acquiring.ErrInvalidDiscount, func() { info.Discounts = nil }},
		{acquiring.ErrInvalidDiscount, func() { info.BasketOrder[0].Discounts = nil }},
	}
}

func TestCreateInvoice_orderOfChecks(t *testing.T) {
	info, split, infoSteps := wrongOrderData()
	in := &acquiring.CreateInvoiceRequest{Amount: 1, PaymentType: acquiring.PaymentVerification, MerchantPaymInfo: info}
	steps := append([]step{
		{acquiring.ErrInvalidAmount, func() { in.Amount = 0 }},
		split,
		{acquiring.ErrSaveCardRequired, func() { in.SaveCardData = &acquiring.SaveCardData{SaveCard: true} }},
	}, infoSteps...)
	in.Currency, in.Validity = -1, -1
	steps = append(steps,
		step{acquiring.ErrInvalidRequest, func() { in.Currency = 0 }},
		step{acquiring.ErrInvalidRequest, func() { in.Validity = 0 }})

	requireOrder(t, func(c *acquiring.Client) error { return errOf(c.CreateInvoice(context.Background(), in)) }, steps)
}

func TestPaymentDirect_orderOfChecks(t *testing.T) {
	info, split, infoSteps := wrongOrderData()
	in := &acquiring.PaymentDirectRequest{
		PaymentType: acquiring.PaymentVerification, InitiationKind: acquiring.InitClient, MerchantPaymInfo: info,
	}
	steps := append([]step{
		{acquiring.ErrInvalidPaymentType, func() { in.PaymentType = "" }},
		split,
		{acquiring.ErrInvalidAmount, func() { in.Amount = 1 }},
	}, infoSteps...)
	steps = append(steps,
		step{acquiring.ErrEmptyRedirectURL, func() { in.RedirectURL = "https://example.com" }},
		step{acquiring.ErrInvalidRequest, func() { in.CardData = docsCard() }},
	)

	requireOrder(t, func(c *acquiring.Client) error { return errOf(c.PaymentDirect(context.Background(), in)) }, steps)
}

func TestWalletPayment_orderOfChecks(t *testing.T) {
	info, split, infoSteps := wrongOrderData()
	in := &acquiring.WalletPaymentRequest{
		CardToken: "tok", PaymentType: acquiring.PaymentVerification,
		InitiationKind: acquiring.InitClient, MerchantPaymInfo: info,
	}
	steps := append([]step{
		{acquiring.ErrInvalidPaymentType, func() { in.PaymentType = "" }},
		split,
		{acquiring.ErrInvalidAmount, func() { in.Amount = 1 }},
	}, infoSteps...)
	steps = append(steps, step{acquiring.ErrInvalidRequest, func() { in.Currency = currency.UAH }})

	requireOrder(t, func(c *acquiring.Client) error { return errOf(c.WalletPayment(context.Background(), in)) }, steps)
}

// No code of ISO 4217 is negative, and neither is a lifetime. Zero leaves the
// field to the bank's default.
func TestNegativeCurrencyOrValidity(t *testing.T) {
	for name, call := range map[string]func(*acquiring.Client, currency.Code, int64) error{
		"CreateInvoiceRequest": func(c *acquiring.Client, ccy currency.Code, validity int64) error {
			return errOf(c.CreateInvoice(t.Context(), &acquiring.CreateInvoiceRequest{Amount: 100, Currency: ccy, Validity: validity}))
		},
		"SubscriptionCreateRequest": func(c *acquiring.Client, ccy currency.Code, validity int64) error {
			return errOf(c.SubscriptionCreate(t.Context(),
				&acquiring.SubscriptionCreateRequest{Amount: 100, Interval: "1m", Currency: ccy, Validity: validity}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, ccy := range []currency.Code{-1, -980} {
				assert.Equal(t, "acquiring: invalid request: "+name+".Currency must be a code from 1 to 999",
					requireRefused(t, acquiring.ErrInvalidRequest, func(c *acquiring.Client) error { return call(c, ccy, 60) }))
			}
			for _, validity := range []int64{-1, -3600} {
				assert.Equal(t, "acquiring: invalid request: "+name+".Validity must not be negative",
					requireRefused(t, acquiring.ErrInvalidRequest, func(c *acquiring.Client) error { return call(c, currency.UAH, validity) }))
			}
			requireSent(t, func(c *acquiring.Client) error { return call(c, 0, 0) })
			requireSent(t, func(c *acquiring.Client) error { return call(c, currency.EUR, 1) })
		})
	}
}

// These rules are documented only: the bank may relax them.
func TestCreateInvoice_documentedOnlyRulesSent(t *testing.T) {
	for name, in := range map[string]acquiring.CreateInvoiceRequest{
		"hold in USD":        {Amount: 100, PaymentType: acquiring.PaymentHold, Currency: currency.USD},
		"hold on a QR desk":  {Amount: 100, PaymentType: acquiring.PaymentHold, QrID: "XJ_DiM4rTd5V"},
		"withAppUrl on a QR": {Amount: 100, QrID: "XJ_DiM4rTd5V", WithAppURL: true},
		"withAppUrl on a verification": {
			PaymentType: acquiring.PaymentVerification, WithAppURL: true,
			SaveCardData: &acquiring.SaveCardData{SaveCard: true},
		},
	} {
		t.Run(name, func(t *testing.T) {
			requireSent(t, func(c *acquiring.Client) error {
				return errOf(c.CreateInvoice(context.Background(), &in))
			})
		})
	}
}

package business

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"math/big"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

// whSpecEvent is the payment example of the specification, tag webhooks.
const whSpecEvent = `{
  "version": 1,
  "payment": {
    "id": "payment_123",
    "externalReference": "external_ref_456",
    "time": 1789043696,
    "completedTime": 1789043700,
    "description": "Оплата рахунку",
    "amount": 1500.00,
    "currencyCode": "UAH",
    "receiptId": "receipt_789",
    "salaryRegistryId": "42d72595-e256-4fcd-aa2f-bc92ae5fe4e4",
    "counterEdrpou": "12345678",
    "counterIban": "UA000000000000000000000000000",
    "companyIban": "UA000000000000000000000000001",
    "counterName": "Контрагент компанії",
    "reverse": false,
    "status": "DONE",
    "ultimateDebit": {
      "name": "Назва кінцевого платника",
      "idCode": "87654321"
    }
  }
}`

// whPayment is the body the Rust SDK's tests vary, so that both SDKs are
// held to the same reasons.
const whPayment = `{"version":1,"payment":{"id":"pay","time":1789043696,"amount":9007199254740993.00,` +
	`"currencyCode":"UAH","reverse":false,"status":"PENDING","companyIban":"PRIVATE","counterName":"PRIVATE",` +
	`"ultimateDebit":{"name":"PRIVATE"},"externalReference":null,"new":42}}`

func whHeaders(eventType string) webhookHeaders {
	return webhookHeaders{
		eventID: whEventID, deliveryID: whDeliveryID, eventType: eventType, sentAt: time.Unix(whUnix, 0),
	}
}

func whRead(t *testing.T, body string) WebhookPayment {
	t.Helper()
	e, u := parseWebhookEvent(whHeaders(whType), []byte(body))
	require.Nil(t, u, "%.200s", body)
	require.NotNil(t, e)

	return e.Payment
}

func whRefused(t *testing.T, body string) *UnparsedWebhook {
	t.Helper()
	e, u := parseWebhookEvent(whHeaders(whType), []byte(body))
	require.Nil(t, e, "%.200s", body)
	require.NotNil(t, u)

	return u
}

// whReplace changes one place of whPayment.
func whReplace(t *testing.T, old, with string) string {
	t.Helper()
	require.Equal(t, 1, strings.Count(whPayment, old), old)

	return strings.Replace(whPayment, old, with, 1)
}

func TestWebhookEvent_SpecExample(t *testing.T) {
	e, u := parseWebhookEvent(whHeaders("payment.incoming"), []byte(whSpecEvent))
	require.Nil(t, u)
	require.NotNil(t, e)
	assert.Equal(t, WebhookEvent{
		EventID:    whEventID,
		DeliveryID: whDeliveryID,
		Type:       WebhookPaymentIncoming,
		Timestamp:  time.Unix(1789043800, 0),
		Payment: WebhookPayment{
			ID:                "payment_123",
			ExternalReference: "external_ref_456",
			Time:              epoch.NewSeconds(time.Unix(1789043696, 0)),
			CompletedTime:     epoch.NewSeconds(time.Unix(1789043700, 0)),
			Description:       "Оплата рахунку",
			Amount:            "1500.00",
			CurrencyCode:      "UAH",
			ReceiptID:         "receipt_789",
			SalaryRegistryID:  "42d72595-e256-4fcd-aa2f-bc92ae5fe4e4",
			CounterEdrpou:     "12345678",
			CounterIBAN:       "UA000000000000000000000000000",
			CompanyIBAN:       "UA000000000000000000000000001",
			CounterName:       "Контрагент компанії",
			Reverse:           false,
			Status:            OperationDone,
			UltimateDebit:     &StatementUltimateDebit{Name: "Назва кінцевого платника", IDCode: "87654321"},
		},
	}, *e)
	assert.Equal(t, "payment_123|DONE|false|payment.incoming", e.DedupKey())
	m, err := e.Payment.AmountMoney()
	require.NoError(t, err)
	assert.Equal(t, money.New(150000, currency.UAH), m)
}

// A stored payment reads back as it was, and is written with the names of
// the specification.
func TestWebhookPayment_JSONRoundTrip(t *testing.T) {
	want := whRead(t, whSpecEvent)
	b, err := json.Marshal(want)
	require.NoError(t, err)
	assert.JSONEq(t, whSpecEvent, `{"version":1,"payment":`+string(b)+`}`)
	assert.Contains(t, string(b), `"amount":1500.00,`)
	var got WebhookPayment
	require.NoError(t, json.Unmarshal(b, &got))
	assert.Equal(t, want, got)

	b, err = json.Marshal(whRead(t, whPayment))
	require.NoError(t, err)
	assert.NotContains(t, string(b), "completedTime", "an unset time is left out")
}

func TestWebhookPayment_Accepted(t *testing.T) {
	p := whRead(t, whPayment)
	assert.Equal(t, json.Number("9007199254740993.00"), p.Amount)
	assert.Empty(t, p.ExternalReference)
	assert.True(t, p.CompletedTime.IsZero())
	assert.Equal(t, OperationPending, p.Status)

	assert.True(t, whRead(t, whReplace(t, `"reverse":false`, `"reverse":true`)).Reverse)
	// A number in a string is read, as monobank-rs reads it.
	assert.Equal(t, json.Number("12.50"), whRead(t, whReplace(t, `9007199254740993.00`, `"12.50"`)).Amount)
	assert.Equal(t, json.Number("1.5E+3"), whRead(t, whReplace(t, `9007199254740993.00`, `1.5E+3`)).Amount)
	assert.Equal(t, json.Number("1e64"), whRead(t, whReplace(t, `9007199254740993.00`, `1e64`)).Amount)
	assert.Equal(t, OperationStatus("NEW"), whRead(t, whReplace(t, `PENDING`, `NEW`)).Status)
	assert.Equal(t, int64(-5), whRead(t, whReplace(t, `1789043696`, `-5`)).Time.Unix())
	assert.Equal(t, &StatementUltimateDebit{}, whRead(t, whReplace(t, `{"name":"PRIVATE"}`, `{}`)).UltimateDebit)

	// The specification asks to ignore what it does not list, and version
	// is not checked.
	for _, body := range []string{
		whReplace(t, `"version":1,`, ``),
		whReplace(t, `"version":1`, `"version":2`),
		whReplace(t, `"version":1`, `"version":1e400`),
		whReplace(t, `"version":1`, `"version":1,"Version":"x","Payment":7`),
		whReplace(t, `"new":42`, `"new":[[{"id":1}]],"New":"\ud800","Reverse":"x","ID":1`),
		whReplace(t, `"new":42`, "\"new\":\"\xff\""),
		whReplace(t, `"id":"pay"`, `"\u0069d":"pay"`),
		" \r\n\t" + whPayment + "\n",
	} {
		assert.Equal(t, p, whRead(t, body), body)
	}
	for _, code := range []string{"980", "uah", "гривня"} {
		assert.Equal(t, code, whRead(t, whReplace(t, `UAH`, code)).CurrencyCode)
	}
}

// An optional field that is absent or null is empty.
func TestWebhookPayment_OptionalFields(t *testing.T) {
	const required = `"id":"pay","time":1,"amount":2,"currencyCode":"UAH","reverse":true,"status":"DONE"`
	want := WebhookPayment{
		ID: "pay", Time: epoch.NewSeconds(time.Unix(1, 0)), Amount: "2", CurrencyCode: "UAH", Reverse: true, Status: "DONE",
	}
	assert.Equal(t, want, whRead(t, `{"payment":{`+required+`}}`))
	for _, f := range []string{"externalReference", "completedTime", "description", "receiptId", "salaryRegistryId",
		"counterEdrpou", "counterIban", "companyIban", "counterName", "ultimateDebit"} {
		assert.Equal(t, want, whRead(t, `{"payment":{`+required+`,"`+f+`":null}}`), f)
		u := whRefused(t, `{"payment":{`+required+`,"`+f+`":null,"`+f+`":null}}`)
		assert.Equal(t, "payment."+f+": duplicate field", u.Reason)
	}
	want.UltimateDebit = &StatementUltimateDebit{}
	assert.Equal(t, want, whRead(t, `{"payment":{`+required+`,"ultimateDebit":{"name":null,"idCode":null}}}`))
}

// The first of the empty fields is named: id, currencyCode, status.
func TestUnparsedWebhook_orderOfEmptyFields(t *testing.T) {
	body := whReplace(t, `"UAH"`, `" "`)
	body = strings.Replace(body, `"PENDING"`, `""`, 1)
	assert.Equal(t, "payment.currencyCode: empty", whRefused(t, body).Reason)
	assert.Equal(t, "payment.id: empty", whRefused(t, strings.Replace(body, `"pay"`, `""`, 1)).Reason)
	// An unknown code is still a payment's.
	e, u := parseWebhookEvent(whHeaders(whType), []byte(whReplace(t, `"UAH"`, `"XYZ"`)))
	require.Nil(t, u)
	assert.Equal(t, "XYZ", e.Payment.CurrencyCode)
}

// The bodies and the reasons of monobank-rs, tests.rs.
func TestUnparsedWebhook_RustCases(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`{`, "the body is not JSON"},
		{``, "the body is not JSON"},
		{"{\"version\":1,\"payment\":\"\xff\"}", "the body holds bytes that are not UTF-8"},
		{`[]`, "body: expected an object, got an array"},
		{`{"version":1}`, "payment: missing"},
		{`{"payment":"PRIVATE"}`, "payment: expected an object, got a string"},
		{whReplace(t, `"pay"`, `""`), "payment.id: empty"},
		{whReplace(t, `"time":1789043696,`, ``), "payment.time: missing"},
		{whReplace(t, `1789043696`, `1.5`), "payment.time: expected an integer, got a number with a fraction or an exponent"},
		{whReplace(t, `1789043696`, `99999999999999`), "payment.time: an integer out of range"},
		{whReplace(t, `9007199254740993.00`, `"PRIVATE"`), "payment.amount: expected a number, got a string"},
		{whReplace(t, `"reverse":false`, `"reverse":"PRIVATE"`), "payment.reverse: expected a boolean, got a string"},
		{whReplace(t, `"PENDING"`, `null`), "payment.status: expected a string, got null"},
		{whReplace(t, `"PENDING"`, `""`), "payment.status: empty"},
		{whReplace(t, `"UAH"`, `""`), "payment.currencyCode: empty"},
		{whReplace(t, `{"name":"PRIVATE"}`, `{"name":7}`), "payment.ultimateDebit.name: expected a string, got an integer"},
		{`{"version":1e400}`, "payment: missing"},
		{whReplace(t, `1789043696`, `1e400`), "payment.time: expected an integer, got a number with a fraction or an exponent"},
		{whReplace(t, `1789043696`, `99999999999999999999`), "payment.time: expected an integer, got a number outside the 64-bit range"},
		{whReplace(t, `"status":"PENDING"`, `"status":"PENDING","status":"DONE"`), "payment.status: duplicate field"},
	} {
		u := whRefused(t, c.body)
		assert.Equal(t, c.want, u.Reason, "%q", c.body)
		assert.Equal(t, c.body, string(u.Body))
		assert.Equal(t, whEventID, u.EventID)
		assert.Equal(t, whDeliveryID, u.DeliveryID)
		assert.Equal(t, WebhookPaymentIncoming, u.Type)
		assert.Equal(t, time.Unix(whUnix, 0), u.Timestamp)
	}
}

// Every required field: absent, null, repeated, of another type, in another
// case of letters.
func TestUnparsedWebhook_RequiredFields(t *testing.T) {
	values := map[string]string{
		"id": `"pay"`, "time": `1789043696`, "amount": `15.5`, "currencyCode": `"UAH"`, "reverse": `false`, "status": `"DONE"`,
	}
	nouns := map[string]string{
		"id": "a string", "time": "an integer", "amount": "a number", "currencyCode": "a string",
		"reverse": "a boolean", "status": "a string",
	}
	order := []string{"id", "time", "amount", "currencyCode", "reverse", "status"}
	// build writes the payment with the member of field replaced.
	build := func(field, member string) string {
		var ms []string
		for _, f := range order {
			m := `"` + f + `":` + values[f]
			if f == field {
				m = member
			}
			if m != "" {
				ms = append(ms, m)
			}
		}

		return `{"payment":{` + strings.Join(ms, ",") + `}}`
	}
	whRead(t, build("", ""))
	for _, f := range order {
		path, v, noun := "payment."+f, values[f], nouns[f]
		upper := strings.ToUpper(f[:1]) + f[1:]
		cases := map[string]string{
			"":                                       "missing",
			`"` + upper + `":` + v:                   "missing",
			`"` + strings.ToUpper(f) + `":` + v:      "missing",
			`"` + f + `":null`:                       "expected " + noun + ", got null",
			`"` + f + `":` + v + `,"` + f + `":` + v: "duplicate field",
			`"` + f + `":null,"` + f + `":` + v:      "duplicate field",
			`"` + f + `":` + v + `,"\u00` + fmt.Sprintf("%02x", f[0]) + f[1:] + `":` + v: "duplicate field",
			`"` + f + `":[` + v + `]`: "expected " + noun + ", got an array",
			`"` + f + `":{"a":1}`:     "expected " + noun + ", got an object",
		}
		for value, got := range map[string]string{
			`true`: "a boolean", `7`: "an integer", `1.5`: "a number with a fraction or an exponent",
			`-99999999999999999999`: "a number outside the 64-bit range", `"PRIVATE"`: "a string",
		} {
			accepted := got == noun || f == "amount" && value != `true` && got != "a string"
			if !accepted {
				cases[`"`+f+`":`+value] = "expected " + noun + ", got " + got
			}
		}
		for member, want := range cases {
			assert.Equal(t, path+": "+want, whRefused(t, build(f, member)).Reason, "%s", build(f, member))
		}
	}
	for body, want := range map[string]string{
		`null`:                        "body: expected an object, got null",
		`"PRIVATE"`:                   "body: expected an object, got a string",
		`12`:                          "body: expected an object, got an integer",
		` true `:                      "body: expected an object, got a boolean",
		`{}`:                          "payment: missing",
		`{"payment":null}`:            "payment: expected an object, got null",
		`{"payment":[]}`:              "payment: expected an object, got an array",
		`{"payment":{},"payment":{}}`: "payment: duplicate field",
		`{"Payment":{}}`:              "payment: missing",
		`{"payment":{}}`:              "payment.id: missing",
		whPayment + `,`:               "the body is not JSON",
		whPayment + whPayment:         "the body is not JSON",
		"\ufeff" + whPayment:          "the body is not JSON",
	} {
		assert.Equal(t, want, whRefused(t, body).Reason, "%s", body)
	}
}

func TestUnparsedWebhook_MoreReasons(t *testing.T) {
	const amount = `9007199254740993.00`
	for _, c := range []struct{ old, with, want string }{
		{amount, `1e400`, "payment.amount: a number out of range"},
		{amount, `-1e-400`, "payment.amount: a number out of range"},
		{amount, `1e65`, "payment.amount: a number out of range"},
		{amount, `1e-65`, "payment.amount: a number out of range"},
		{amount, `0e99999999999999999999999`, "payment.amount: a number out of range"},
		{amount, `"1e400"`, "payment.amount: expected a number, got a string"},
		{amount, `""`, "payment.amount: expected a number, got a string"},
		{amount, `" 12"`, "payment.amount: expected a number, got a string"},
		{amount, `"12,50"`, "payment.amount: expected a number, got a string"},
		{amount, `"+1"`, "payment.amount: expected a number, got a string"},
		{amount, `"\ud800"`, "payment.amount: expected a number, got a string"},
		{`"pay"`, `" \t\u00a0"`, "payment.id: empty"},
		{`"PENDING"`, `" \t"`, "payment.status: empty"},
		{`"UAH"`, `" \t\u00a0"`, "payment.currencyCode: empty"},
		{`"pay"`, `"\ud800"`, "payment.id: expected a string, got a string that is not valid Unicode"},
		{`"externalReference":null`, `"externalReference":7`, "payment.externalReference: expected a string, got an integer"},
		{`"externalReference":null`, `"completedTime":"PRIVATE"`, "payment.completedTime: expected an integer, got a string"},
		{`"externalReference":null`, `"completedTime":253402207201`, "payment.completedTime: an integer out of range"},
		{`{"name":"PRIVATE"}`, `"PRIVATE"`, "payment.ultimateDebit: expected an object, got a string"},
		{`{"name":"PRIVATE"}`, `{"name":{"PRIVATE":1}}`, "payment.ultimateDebit.name: expected a string, got an object"},
		{`{"name":"PRIVATE"}`, `{"idCode":["PRIVATE"]}`, "payment.ultimateDebit.idCode: expected a string, got an array"},
		{`{"name":"PRIVATE"}`, `{"name":null,"name":null}`, "payment.ultimateDebit.name: duplicate field"},
		{`1789043696`, `9223372036854775808`, "payment.time: an integer out of range"},
		{`1789043696`, `18446744073709551616`, "payment.time: expected an integer, got a number outside the 64-bit range"},
		{`1789043696`, `-377705023202`, "payment.time: an integer out of range"},
		// A field of another type comes before an empty one, whatever the
		// order of the fields, as in monobank-rs.
		{`"id":"pay","time":1789043696`, `"id":"","time":"PRIVATE"`, "payment.time: expected an integer, got a string"},
		// The first field in the order of the specification, not of the body.
		{`"reverse":false,"status":"PENDING"`, `"status":1,"reverse":1`, "payment.reverse: expected a boolean, got an integer"},
	} {
		assert.Equal(t, c.want, whRefused(t, whReplace(t, c.old, c.with)).Reason, "%s", c.with)
	}
	for _, last := range []string{`253402207200`, `-377705023201`} {
		whRead(t, whReplace(t, `1789043696`, last))
	}
}

// The payment is never guessed from a deeply nested body, and nothing fails
// on one. One deeper than encoding/json reads is unparsed.
func TestUnparsedWebhook_DeepNesting(t *testing.T) {
	deep := strings.Repeat("[", 100_000) + strings.Repeat("]", 100_000)
	assert.Equal(t, "the body is nested deeper than the decoder reads",
		whRefused(t, whReplace(t, `"new":42`, `"new":`+deep)).Reason)
	u := whRefused(t, whReplace(t, `"pay"`, deep))
	assert.Regexp(t, whReason, u.Reason)
	assert.True(t, strings.HasPrefix(u.Reason, "payment.id: expected a string, got "), u.Reason)
	assert.NotEmpty(t, u.Report())
}

// exactMinor is the amount in minor units by rational arithmetic; whole is
// false when a fraction of a minor unit is left.
func exactMinor(t testing.TB, amount string, decimals int) (minor *big.Int, whole bool) {
	r, ok := new(big.Rat).SetString(amount)
	if !ok {
		t.Fatalf("big.Rat does not read %q", amount)
	}
	r.Mul(r, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)))

	return new(big.Int).Quo(r.Num(), r.Denom()), r.IsInt()
}

func checkAmount(t testing.TB, amount, code string, decimals int) {
	want, whole := exactMinor(t, amount, decimals)
	m, err := WebhookPayment{Amount: json.Number(amount), CurrencyCode: code}.AmountMoney()
	switch {
	case !whole:
		if err == nil || strings.Contains(err.Error(), money.ErrOverflow.Error()) {
			t.Fatalf("%s %s: got %v, %v; want an error about the extra digits", amount, code, m, err)
		}
	case !want.IsInt64():
		if err == nil || !strings.Contains(err.Error(), money.ErrOverflow.Error()) {
			t.Fatalf("%s %s: got %v, %v; want an overflow", amount, code, m, err)
		}
	case err != nil || m.Minor != want.Int64() || m.Code.String() != code:
		t.Fatalf("%s %s: got %v, %v; want %s", amount, code, m, err, want)
	}
}

func TestWebhookPayment_AmountMoney(t *testing.T) {
	for _, c := range []struct {
		amount, code string
		want         int64
	}{
		{"1500.00", "UAH", 150000},
		{"1500", "UAH", 150000},
		{"0.01", "UAH", 1},
		{"-0.01", "UAH", -1},
		{"1500.00", "980", 150000},
		{"15.50", "HRK", 1550},
		{"15.50", "ANG", 1550},
		{"1500.00", "JPY", 1500},
		{"1500.00", "KWD", 1500000},
		{"0.001", "KWD", 1},
		{"0.0010", "KWD", 1},
		{"1e2", "UAH", 10000},
		{"1E+2", "JPY", 100},
		{"1.5E+3", "UAH", 150000},
		{"15000e-2", "JPY", 150},
		{"12345e-2", "UAH", 12345},
		{"-0", "UAH", 0},
		{"-0.000", "JPY", 0},
		{"0e99999999999999999999", "UAH", 0},
		{"0.00e-400", "UAH", 0},
		{"1" + strings.Repeat("0", 50) + "e-50", "UAH", 100},
		{"0." + strings.Repeat("0", 50) + "1e51", "UAH", 100},
		{"1e0000000000000000000000002", "UAH", 10000},
		{"92233720368547758.07", "UAH", math.MaxInt64},
		{"-92233720368547758.08", "UAH", math.MinInt64},
		{"9223372036854775807", "JPY", math.MaxInt64},
		{"9007199254740993.00", "UAH", 900719925474099300},
	} {
		m, err := WebhookPayment{Amount: json.Number(c.amount), CurrencyCode: c.code}.AmountMoney()
		require.NoError(t, err, "%s %s", c.amount, c.code)
		code, _ := currency.Parse(c.code)
		assert.Equal(t, money.New(c.want, code), m, "%s %s", c.amount, c.code)
	}

	const digits = "7319"
	for _, c := range []struct {
		amount, code string
		is           error
	}{
		{"73.191", "UAH", nil},
		{"0.001", "UAH", nil},
		{"-0.001", "UAH", nil},
		{"7319.5", "JPY", nil},
		{"7.3191", "KWD", nil},
		{"7319e-400", "UAH", nil},
		{"7319e-99999999999999999999", "UAH", nil},
		{"73190000000000000000.001", "UAH", nil},
		{"92233720368547758.08", "UAH", money.ErrOverflow},
		{"-92233720368547758.09", "UAH", money.ErrOverflow},
		{"7319e400", "UAH", money.ErrOverflow},
		{"1e400", "JPY", money.ErrOverflow},
		{"-7319e99999999999999999999", "UAH", money.ErrOverflow},
		{"7319", "", ErrUnknownCurrency},
		{"7319", "PRIVATE7319", ErrUnknownCurrency},
		{"7319", "7319", ErrUnknownCurrency},
		{"7319", "uah", ErrUnknownCurrency},
		{"7319", "XAU", ErrUnknownCurrency},
		{"", "UAH", nil},
		{"7319x", "UAH", nil},
		{"+7319", "UAH", nil},
		{"07319", "UAH", nil},
		{".7319", "UAH", nil},
		{"7319.", "UAH", nil},
		{"7319e", "UAH", nil},
		{" 7319", "UAH", nil},
		{"7319\n", "UAH", nil},
		{`"7319"`, "UAH", nil},
		{"[7319]", "UAH", nil},
		{"0x7319", "UAH", nil},
		{"73_19", "UAH", nil},
		{"73/19", "UAH", nil},
		{"NaN", "UAH", nil},
	} {
		m, err := WebhookPayment{Amount: json.Number(c.amount), CurrencyCode: c.code}.AmountMoney()
		require.Error(t, err, "%q %q", c.amount, c.code)
		assert.Zero(t, m)
		for _, sentinel := range []error{money.ErrOverflow, ErrUnknownCurrency} {
			if sentinel == c.is {
				assert.ErrorIs(t, err, sentinel, "%q %q", c.amount, c.code)
			} else {
				assert.NotErrorIs(t, err, sentinel, "%q %q", c.amount, c.code)
			}
		}
		assert.NotContains(t, err.Error(), digits)
		assert.NotContains(t, err.Error(), "PRIVATE")
	}
}

// Every way to place the point and the exponent in a few digits agrees with
// rational arithmetic.
func TestWebhookPayment_AmountMoney_BigRat(t *testing.T) {
	for _, d := range []string{"0", "1", "10", "105", "1500", "100000", "9223372036854775807", "9223372036854775808"} {
		for at := 1; at <= len(d); at++ {
			if at > 1 && d[0] == '0' {
				continue
			}
			mantissa := d[:at]
			if at < len(d) {
				mantissa += "." + d[at:]
			}
			for exp := -24; exp <= 24; exp++ {
				for _, sign := range []string{"", "-"} {
					for code, decimals := range map[string]int{"UAH": 2, "JPY": 0, "KWD": 3} {
						checkAmount(t, fmt.Sprintf("%s%se%d", sign, mantissa, exp), code, decimals)
					}
				}
			}
		}
	}
}

func whEvent(id, status string, reverse bool, eventType string) WebhookEvent {
	return WebhookEvent{
		Type:    WebhookEventType(eventType),
		Payment: WebhookPayment{ID: id, Status: OperationStatus(status), Reverse: reverse},
	}
}

func TestWebhookEvent_DedupKey(t *testing.T) {
	for _, c := range []struct {
		event WebhookEvent
		want  string
	}{
		{whEvent("payment_123", "DONE", false, "payment.incoming"), "payment_123|DONE|false|payment.incoming"},
		{whEvent("payment_123", "DONE", true, "payment.incoming"), "payment_123|DONE|true|payment.incoming"},
		{whEvent("payment_123", "DONE", false, "payment.outgoing"), "payment_123|DONE|false|payment.outgoing"},
		{whEvent("payment_123", "PENDING", false, "payment.incoming"), "payment_123|PENDING|false|payment.incoming"},
		{whEvent("a|b", "DONE", false, "payment.incoming"), "a%7Cb|DONE|false|payment.incoming"},
		{whEvent("a%7Cb", "DONE", false, "payment.incoming"), "a%257Cb|DONE|false|payment.incoming"},
		{whEvent("a%257Cb", "DONE", false, "payment.incoming"), "a%25257Cb|DONE|false|payment.incoming"},
		{whEvent("a", "b|c", false, "payment.incoming"), "a|b%7Cc|false|payment.incoming"},
		{whEvent("a|b", "c", false, "payment.incoming"), "a%7Cb|c|false|payment.incoming"},
		{whEvent("%", "|", false, "%|"), "%25|%7C|false|%25%7C"},
		{whEvent("платіж", "DONE", false, "payment.incoming"), "платіж|DONE|false|payment.incoming"},
	} {
		assert.Equal(t, c.want, c.event.DedupKey())
	}
	// A repeat has new header values and the same key.
	e, _ := parseWebhookEvent(whHeaders(whType), []byte(whSpecEvent))
	h := whHeaders(whType)
	h.eventID, h.deliveryID, h.sentAt = h.deliveryID, h.eventID, h.sentAt.Add(5*time.Minute)
	repeat, _ := parseWebhookEvent(h, []byte(whSpecEvent))
	require.NotNil(t, e)
	require.NotNil(t, repeat)
	assert.Equal(t, e.DedupKey(), repeat.DedupKey())
	assert.NotEqual(t, e, repeat)
}

// whLogged is v as every way of printing shows it.
func whLogged(v any) string {
	var b bytes.Buffer
	for _, h := range []any{v, []any{v}, struct{ V any }{v}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%q", "%x"} {
			fmt.Fprintf(&b, verb+"\n", h)
		}
	}
	slog.New(slog.NewJSONHandler(&b, nil)).Info("x", "v", v)
	slog.New(slog.NewTextHandler(&b, nil)).Info("x", "v", v)

	return b.String()
}

func TestWebhookEvent_Masked(t *testing.T) {
	e := WebhookEvent{
		EventID: whEventID, DeliveryID: whDeliveryID, Type: WebhookPaymentIncoming, Timestamp: time.Unix(whUnix, 0),
		Payment: WebhookPayment{
			ID: "payment_123", ExternalReference: "external_ref_456", Description: "PRIVATE", Amount: "1500.00",
			CurrencyCode: "UAH", ReceiptID: "PRIVATE", SalaryRegistryID: "PRIVATE", CounterEdrpou: "PRIVATE",
			CounterIBAN: "UA21PRIVATEQZQZ", CompanyIBAN: "UA21PRIVATEXWXW", CounterName: "PRIVATE", Status: OperationDone,
			UltimateDebit: &StatementUltimateDebit{Name: "PRIVATE", IDCode: "PRIVATE"},
		},
	}
	for _, v := range []any{e, &e, e.Payment, &e.Payment} {
		out := whLogged(v)
		assert.NotContains(t, out, "PRIVATE")
		assert.NotContains(t, out, fmt.Sprintf("%x", "PRIVATE"))
		// The last four of each IBAN. Letters: digits also occur in the log's own time.
		assert.NotContains(t, out, "QZQZ")
		assert.NotContains(t, out, "XWXW")
		// What tells one event from another stays readable.
		for _, shown := range []string{"payment_123", "external_ref_456", "1500.00", "UAH", "DONE",
			"companyIban:***", "counterIban:***", "counterName:***", "ultimateDebitSet"} {
			assert.Contains(t, out, shown)
		}
	}
	for _, shown := range []string{whEventID, whDeliveryID, "payment.incoming"} {
		assert.Contains(t, whLogged(e), shown)
	}
}

// whReason is the vocabulary of reasons: paths of the specification's names
// and names of JSON types.
var whReason = func() *regexp.Regexp {
	const (
		field = `(id|externalReference|time|completedTime|description|amount|currencyCode|receiptId|salaryRegistryId|` +
			`counterEdrpou|counterIban|companyIban|counterName|reverse|status|ultimateDebit(\.(name|idCode))?)`
		want = `(an object|a string|an integer|a number|a boolean)`
		got  = `(null|a boolean|an integer|a number outside the 64-bit range|a number with a fraction or an exponent|` +
			`a string|a string that is not valid Unicode|an array|an object)`
	)

	return regexp.MustCompile(`^(the body is not JSON|the body holds bytes that are not UTF-8|` +
		`body: expected an object, got ` + got + `|` +
		`payment(\.` + field + `)?: (missing|duplicate field|expected ` + want + `, got ` + got + `)|` +
		`payment\.(id|currencyCode|status): empty|payment\.(time|completedTime): an integer out of range|` +
		`payment\.amount: a number out of range)$`)
}()

// decodedPayment reads the payment with encoding/json, as an independent
// check of what the parser accepted.
func decodedPayment(body []byte) (payment map[string]any, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root map[string]any
	if dec.Decode(&root) != nil {
		return nil, false
	}
	payment, ok = root["payment"].(map[string]any)

	return payment, ok
}

func FuzzWebhookPayment(f *testing.F) {
	for _, s := range []string{whSpecEvent, whPayment, `{`, `[]`, `{"payment":{}}`, `{"payment":{"id":"\ud800"}}`,
		`{"payment":{"id":"a","time":1,"amount":"1","currencyCode":"UAH","reverse":true,"status":"DONE"}}`,
		`{"payment":{"id":"a","time":-0,"amount":1e64,"currencyCode":"","reverse":true,"reverse":false,"status":"D"}}`,
		"{\"payment\":\"\xff\"}"} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		e, u := parseWebhookEvent(whHeaders(whType), body)
		if (e == nil) == (u == nil) {
			t.Fatalf("event %v, unparsed %v", e != nil, u != nil)
		}
		if u != nil {
			if !whReason.MatchString(u.Reason) {
				t.Fatalf("reason %q", u.Reason)
			}
			if n := len(u.IssueURL()); n > 6<<10 {
				t.Fatalf("a link of %d bytes", n)
			}

			return
		}
		p := e.Payment
		if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(string(p.Status)) == "" {
			t.Fatal("an empty id or status")
		}
		if _, err := json.Marshal(p); err != nil {
			t.Fatal(err)
		}
		d, ok := decodedPayment(body)
		if !ok {
			// encoding/json limits the nesting; the parser does not.
			if json.Valid(body) {
				t.Fatal("read a payment that is not there")
			}

			return
		}
		if d["id"] != p.ID || d["status"] != string(p.Status) || d["reverse"] != p.Reverse ||
			d["currencyCode"] != p.CurrencyCode || fmt.Sprint(d["amount"]) != string(p.Amount) {
			t.Fatalf("read %q %q %v %q %q from %q", p.ID, p.Status, p.Reverse, p.CurrencyCode, p.Amount, body)
		}
	})
}

// jsonNumber is the grammar of RFC 8259, section 6.
var jsonNumber = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE]([+-]?[0-9]+))?$`)

func FuzzWebhookAmount(f *testing.F) {
	for _, s := range []string{"1500.00", "0.001", "1e2", "-0", "1e400", "-1.5E+3", "9223372036854775807", "", "1.", "07"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, amount string) {
		m := jsonNumber.FindStringSubmatch(amount)
		if m == nil || strings.HasSuffix(amount, "\n") {
			if got, err := (WebhookPayment{Amount: json.Number(amount), CurrencyCode: "UAH"}).AmountMoney(); err == nil {
				t.Fatalf("%q is not a number, got %v", amount, got)
			}

			return
		}
		if exp := strings.TrimLeft(m[4], "+-0"); len(exp) > 3 {
			// big.Rat would write out every digit. No panic is all there is
			// to check.
			_, _ = WebhookPayment{Amount: json.Number(amount), CurrencyCode: "UAH"}.AmountMoney()

			return
		}
		for code, decimals := range map[string]int{"UAH": 2, "JPY": 0, "KWD": 3} {
			checkAmount(t, amount, code, decimals)
		}
	})
}

func FuzzWebhookDedupKey(f *testing.F) {
	f.Add("a|b", "c", true, "payment.x", "a", "b|c", true, "payment.x")
	f.Add("a%7Cb", "c", true, "payment.x", "a|b", "c", true, "payment.x")
	f.Add("a", "b", true, "payment.x", "a", "b", false, "payment.x")
	f.Add("a", "b", true, "payment.x", "a", "b", true, "payment.y")
	f.Fuzz(func(t *testing.T, id1, status1 string, rev1 bool, type1, id2, status2 string, rev2 bool, type2 string) {
		a, b := whEvent(id1, status1, rev1, type1), whEvent(id2, status2, rev2, type2)
		same := id1 == id2 && status1 == status2 && rev1 == rev2 && type1 == type2
		if (a.DedupKey() == b.DedupKey()) != same {
			t.Fatalf("%q and %q: same event %v", a.DedupKey(), b.DedupKey(), same)
		}
		// The parts can be read back, so no two events share a key.
		parts := strings.Split(a.DedupKey(), "|")
		if len(parts) != 4 {
			t.Fatalf("%q has %d parts", a.DedupKey(), len(parts))
		}
		for i, want := range []string{id1, status1, fmt.Sprint(rev1), type1} {
			if got := strings.ReplaceAll(strings.ReplaceAll(parts[i], "%7C", "|"), "%25", "%"); got != want {
				t.Fatalf("part %d of %q is %q, want %q", i, a.DedupKey(), got, want)
			}
		}
	})
}

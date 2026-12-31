package business_test

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

// The expected values below are from the published corp-api spec, schemas
// CreatePaymentRequest and UltimateDebitDto:
//
//	destination        minLength 6, maxLength 420, required
//	amount             minimum 1, maximum 10000000000, required
//	payCode            minLength 3, maxLength 3
//	additionalInfo     pattern .{6,130}
//	externalReference  minLength 3, maxLength 256
//	ultimateDebit.name minLength 3, maxLength 240, required in the object

func limitsRequest() business.PaymentRequest {
	return business.PaymentRequest{
		SenderIBAN:  "UA293220010000026000000000001",
		Receiver:    business.PaymentReceiver{IBAN: "UA293220010000026002700000001", EDRPOU: "12345678", Name: "ТОВ"},
		Destination: "оплата за послуги",
		Amount:      100,
		Currency:    "980",
	}
}

// prepare sends in to a fake server and returns the bodies it received.
func prepare(t *testing.T, in *business.PaymentRequest) ([][]byte, error) {
	t.Helper()
	var calls atomic.Int32
	bodies := make(chan []byte, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		bodies <- b
		_, _ = w.Write([]byte(`{"id":"pmt-1"}`))
	}))
	defer srv.Close()
	c := business.New("test-token", monobank.WithBaseURL(srv.URL), monobank.WithHTTPClient(srv.Client()))
	defer func() { _ = c.Close() }()

	_, err := c.PreparePayment(t.Context(), "key-1", in)
	close(bodies)
	var got [][]byte
	for b := range bodies {
		got = append(got, b)
	}
	require.Len(t, got, int(calls.Load()))
	return got, err
}

func assertRefused(t *testing.T, in business.PaymentRequest, field string) {
	t.Helper()
	sent, err := prepare(t, &in)
	require.ErrorIs(t, err, business.ErrInvalidRequest)
	assert.Contains(t, err.Error(), ": "+field+" ")
	var apiErr *monobank.APIError
	assert.NotErrorAs(t, err, &apiErr)
	assert.Empty(t, sent, "a refused request is not sent")
}

func assertSentUnchanged(t *testing.T, in business.PaymentRequest) {
	t.Helper()
	want, err := json.Marshal(in)
	require.NoError(t, err)
	before := in
	sent, err := prepare(t, &in)
	require.NoError(t, err)
	require.Len(t, sent, 1)
	assert.JSONEq(t, string(want), string(sent[0]))
	assert.Equal(t, before, in)
}

func TestPreparePayment_textLimits(t *testing.T) {
	fields := []struct {
		name     string
		min, max int
		optional bool // an empty string stays out of the JSON
		set      func(*business.PaymentRequest, string)
	}{
		{"destination", 6, 420, false, func(r *business.PaymentRequest, s string) { r.Destination = s }},
		{"payCode", 3, 3, true, func(r *business.PaymentRequest, s string) { r.PayCode = s }},
		{"additionalInfo", 6, 130, true, func(r *business.PaymentRequest, s string) { r.AdditionalInfo = s }},
		{"externalReference", 3, 256, true, func(r *business.PaymentRequest, s string) { r.ExternalReference = s }},
		{"ultimateDebit.name", 3, 240, false, func(r *business.PaymentRequest, s string) {
			r.UltimateDebit = &business.UltimateDebit{ID: "3096889974", Name: s}
		}},
	}
	// One character each, of 1, 2, 3 and 4 bytes. The emoji is also two
	// UTF-16 units. A space is a character like any other in the spec.
	chars := map[string]string{"latin": "a", "Cyrillic": "ї", "euro": "€", "emoji": "😀", "space": " "}

	for _, f := range fields {
		t.Run(f.name, func(t *testing.T) {
			for name, ch := range chars {
				for _, n := range []int{1, f.min - 1, f.max + 1} {
					t.Run(name+" refused", func(t *testing.T) {
						in := limitsRequest()
						f.set(&in, strings.Repeat(ch, n))
						assertRefused(t, in, f.name)
					})
				}
				for _, n := range []int{f.min, f.max} {
					t.Run(name+" at a limit", func(t *testing.T) {
						in := limitsRequest()
						f.set(&in, strings.Repeat(ch, n))
						// A purpose or a reference of whitespace only is none.
						if name == "space" && (f.name == "destination" || f.name == "externalReference") {
							assertRefused(t, in, f.name)
							return
						}
						assertSentUnchanged(t, in)
					})
				}
			}
			t.Run("empty", func(t *testing.T) {
				in := limitsRequest()
				f.set(&in, "")
				if f.optional {
					assertSentUnchanged(t, in)
				} else {
					assertRefused(t, in, f.name)
				}
			})
		})
	}
}

// In an ECMA 262 pattern, which OpenAPI uses, "." matches everything but
// these four line terminators.
func TestPreparePayment_additionalInfoLineBreak(t *testing.T) {
	for _, lb := range []string{"\n", "\r", "\u2028", "\u2029"} {
		in := limitsRequest()
		in.AdditionalInfo = "abcdef" + lb + "abcdef"
		assertRefused(t, in, "additionalInfo")
	}
	in := limitsRequest()
	in.AdditionalInfo = "abc\tdef\u0085"
	assertSentUnchanged(t, in)

	// The spec has no pattern for the other fields.
	in = limitsRequest()
	in.Destination = "abc\ndef"
	assertSentUnchanged(t, in)
}

func TestPreparePayment_amountLimits(t *testing.T) {
	for _, amount := range []int64{math.MinInt64, -1, 0, 10_000_000_001, math.MaxInt64} {
		in := limitsRequest()
		in.Amount = amount
		assertRefused(t, in, "amount")
	}
	for _, amount := range []int64{1, 10_000_000_000} {
		in := limitsRequest()
		in.Amount = amount
		assertSentUnchanged(t, in)
	}
}

func TestPreparePayment_limitErrorHasNoValue(t *testing.T) {
	const text = "Їжак"
	for name, tc := range map[string]struct {
		set   func(*business.PaymentRequest)
		value string
	}{
		"length range":  {func(r *business.PaymentRequest) { r.Destination = text }, text},
		"exact length":  {func(r *business.PaymentRequest) { r.PayCode = text }, text},
		"line break":    {func(r *business.PaymentRequest) { r.AdditionalInfo = text + "\n" + text }, text},
		"amount limits": {func(r *business.PaymentRequest) { r.Amount = -987654321 }, "987654321"},
	} {
		t.Run(name, func(t *testing.T) {
			in := limitsRequest()
			tc.set(&in)
			_, err := prepare(t, &in)
			require.ErrorIs(t, err, business.ErrInvalidRequest)
			assert.NotContains(t, err.Error(), tc.value)
		})
	}
}

// The spec marks these fields as required; a blank value names nothing. As
// monobank-rs.
func TestPreparePayment_blankRequiredFields(t *testing.T) {
	fields := map[string]func(*business.PaymentRequest, string){
		"senderIban":      func(r *business.PaymentRequest, s string) { r.SenderIBAN = s },
		"receiver.iban":   func(r *business.PaymentRequest, s string) { r.Receiver.IBAN = s },
		"receiver.edrpou": func(r *business.PaymentRequest, s string) { r.Receiver.EDRPOU = s },
		"receiver.name":   func(r *business.PaymentRequest, s string) { r.Receiver.Name = s },
		"ultimateDebit.id": func(r *business.PaymentRequest, s string) {
			r.UltimateDebit = &business.UltimateDebit{ID: s, Name: "ТОВ ПРИКЛАД"}
		},
	}
	for name, set := range fields {
		t.Run(name, func(t *testing.T) {
			for _, blank := range []string{"", " ", "\t\r\n", "\u00a0\u2003\u3000"} {
				in := limitsRequest()
				set(&in, blank)
				assertRefused(t, in, name)
			}
			if strings.HasSuffix(name, "ban") {
				return // see TestRequestValues_iban
			}
			in := limitsRequest()
			set(&in, " a 1 ")
			assertSentUnchanged(t, in)
		})
	}
}

// The length is checked before the blank reference.
func TestPreparePayment_externalReferenceLengthFirst(t *testing.T) {
	in := limitsRequest()
	in.ExternalReference = "  "

	_, err := prepare(t, &in)

	require.ErrorIs(t, err, business.ErrInvalidRequest)
	assert.Contains(t, err.Error(), "3 to 256")
}

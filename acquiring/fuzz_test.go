package acquiring

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"net/http"
	"strings"
	"testing"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func FuzzParsePubKey(f *testing.F) {
	f.Add([]byte(""))
	f.Add([]byte("not-base64!!!"))
	f.Add([]byte("LS0tLS1CRUdJTiBQVUJMSUMgS0VZLS0tLS0K")) // "-----BEGIN PUBLIC KEY-----\n"
	f.Add([]byte("AAAA"))                                 // valid base64 of 3 zero bytes (not a key)

	f.Fuzz(func(t *testing.T, raw []byte) {
		// Property: ParsePubKey must never panic. Invalid base64,
		// invalid PEM, invalid SPKI, wrong curve — all return error.
		_, _ = ParsePubKey(raw)
	})
}

func FuzzParseWebhook(f *testing.F) {
	f.Add([]byte(`{"invoiceId":"i1","status":"success","amount":1000,"ccy":980,"createdDate":"2026-01-01T00:00:00Z","modifiedDate":"2026-01-01T00:00:01Z"}`))
	f.Add([]byte(`{}`))
	f.Add([]byte(``))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"status":"created","amount":"not-a-number"}`))

	f.Fuzz(func(t *testing.T, body []byte) {
		// Property: never panic. Invalid payloads return error.
		_, _ = ParseWebhook(body)
	})
}

func FuzzAsAPIError(f *testing.F) {
	f.Add([]byte(`{"errCode":"NOT_FOUND","errText":"bad"}`))
	f.Add([]byte(`{"errCode":1001,"errText":"bad"}`))
	f.Add([]byte(`{"errCode":1e3,"errText":"bad"}`))
	f.Add([]byte(`{"errCode":"1001","errText":5}`))
	f.Add([]byte(`{"errCode":[1],"errText":{"a":1}}`))
	f.Add([]byte(`{"errCode":null}`))
	f.Add([]byte(`{"errCode":1001`))
	f.Add([]byte(`<html>error</html>`))
	f.Add([]byte(``))

	f.Fuzz(func(t *testing.T, body []byte) {
		// Property: never panics, and the status always comes through.
		// A body that is not valid JSON gives no code and no text.
		e, ok := AsAPIError(&monobank.APIError{StatusCode: 400, Body: body})
		if !ok || e.StatusCode != 400 {
			t.Fatalf("lost the status: ok=%v err=%+v", ok, e)
		}
		if !json.Valid(body) && (e.Code != "" || e.Text != "") {
			t.Fatalf("fields from a body that is not JSON: %+v", e)
		}
	})
}

// doerFunc is a [monobank.HTTPDoer] without a network.
type doerFunc func(*http.Request) (*http.Response, error)

func (f doerFunc) Do(r *http.Request) (*http.Response, error) { return f(r) }

func FuzzDiscountValue(f *testing.F) {
	for _, v := range []float64{0.01, 0.009, 0.015, 0.29, 1, 10.5, 300, 300.5, 4.35, 1e21, 0, -1, math.NaN(), math.Inf(1)} {
		for mode := range uint8(3) {
			f.Add(v, mode)
			f.Add(v, mode|4)
		}
	}

	f.Fuzz(func(t *testing.T, v float64, pick uint8) {
		// Fuzzed floats almost never have two decimals, so half of the
		// inputs are turned into hundredths.
		if pick&4 != 0 {
			v = math.Trunc(math.Mod(v, 1e9)) / 100
		}
		mode := []AdjustmentMode{AdjustmentPercent, AdjustmentValue, "FUTURE"}[pick%4%3]

		// The oracle reads the number as the bank would, from the JSON the
		// SDK would send, with exact arithmetic and the words of the spec:
		// minimum 0.01, multipleOf 0.01, a whole number for VALUE.
		allowed := false
		if wire, err := json.Marshal(v); err == nil {
			exact, ok := new(big.Rat).SetString(string(wire))
			if !ok {
				t.Fatalf("encoding/json wrote %s", wire)
			}
			allowed = exact.Cmp(big.NewRat(1, 100)) >= 0 &&
				new(big.Rat).Mul(exact, big.NewRat(100, 1)).IsInt() &&
				(mode != AdjustmentValue || exact.IsInt())
		}

		sent := 0
		cli := New("tok", monobank.WithHTTPDoer(doerFunc(func(*http.Request) (*http.Response, error) {
			sent++
			return &http.Response{
				StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"invoiceId":"i","pageUrl":"https://pay"}`)),
			}, nil
		})))
		_, err := cli.CreateInvoice(t.Context(), &CreateInvoiceRequest{
			Amount:           1,
			MerchantPaymInfo: &MerchantPaymInfo{Discounts: []Adjustment{{Mode: mode, Value: v}}},
		})
		switch {
		case allowed && (err != nil || sent != 1):
			t.Fatalf("%v %s: err=%v, sent=%d, want it sent", v, mode, err, sent)
		case !allowed && (!errors.Is(err, ErrInvalidDiscount) || sent != 0):
			t.Fatalf("%v %s: err=%v, sent=%d, want ErrInvalidDiscount", v, mode, err, sent)
		}
	})
}

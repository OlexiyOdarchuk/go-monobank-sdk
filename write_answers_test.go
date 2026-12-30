package monobank_test

import (
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

// cutBody gives text and then breaks off.
type cutBody struct{ r io.Reader }

func (b cutBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err == io.EOF { //nolint:errorlint // as readers return it
		err = io.ErrUnexpectedEOF
	}

	return n, err
}

// notes are the ways in which the packages say that a write may have been done.
var notes = []string{"may have been", "the outcome is unknown: the bank answered 200", "do not repeat it", "may be cancelled"}

// Every method that changes something says so after an answer that broke off,
// once, and keeps the cause. The lists of the writes are those of
// TestEveryWriteIsSentOnceOrRepeatable.
func TestEveryWrite_brokenAnswer(t *testing.T) {
	var status int
	doer := monobank.WithHTTPDoer(doFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Request: r, Body: io.NopCloser(cutBody{strings.NewReader(`{"a":`)})}, nil
	}))
	explicit := explicitCalls(t)
	checked := 0
	for name, c := range clients(t, "token", doer, monobank.WithRetry(1, 0, 0)) {
		v := reflect.ValueOf(c)
		for i := range v.NumMethod() {
			full := name + "." + v.Type().Method(i).Name
			if full == "openbanking.CancelPayment" || full == "openbanking.RequestTestCertificate" {
				continue // a 204 without a body; needs a client of [openbanking.NewSandbox]
			}
			why, write := writesSentOnce[full]
			if !write {
				if why, write = writesRepeatable[full]; !write || strings.Contains(why, "a read") {
					continue
				}
			}
			call := func() error {
				if f, ok := explicit[full]; ok {
					return f(t.Context(), c)
				}
				var err error
				for _, text := range texts {
					if err = lastError(t.Context(), v.Method(i), text); errors.Is(err, io.ErrUnexpectedEOF) {
						break
					}
				}

				return err
			}
			var err error
			for _, status = range []int{http.StatusOK, http.StatusCreated} {
				if err = call(); errors.Is(err, io.ErrUnexpectedEOF) {
					break
				}
			}
			if status = http.StatusNoContent; !errors.Is(err, io.ErrUnexpectedEOF) && call() == nil {
				continue // the bank answers it with a 204 alone, which has no body
			}
			if !assert.ErrorIs(t, err, io.ErrUnexpectedEOF, full) {
				continue
			}
			checked++
			said := 0
			for _, note := range notes {
				said += strings.Count(err.Error(), note)
			}
			assert.Equal(t, 1, said, "%s: %v", full, err)
			assert.False(t, monobank.NotSent(err), full)
		}
	}
	require.Greater(t, checked, 30)
}

// A write whose JSON came whole before the break returns it.
func TestWrites_wholeJSONBeforeTheBreak(t *testing.T) {
	ctx := t.Context()
	for name, tc := range map[string]struct {
		status int
		body   string
		call   func(...monobank.Option) error
	}{
		"personal.CancelPayment": {200, `{"paymentId":"p","status":"canceled"}`, func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).CancelPayment(ctx, "p"))
		}},
		"personal.CreatePayment": {200, `{"paymentId":"p"}`, func(o ...monobank.Option) error {
			return fails(personal.New("tok", o...).CreatePayment(ctx, personal.PaymentCreateRequest{
				ExternalID: "order", Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: "0500000000"},
				Amount: money.New(15000, currency.UAH), Purpose: "purpose", CallbackURL: "https://example.test/callback",
			}))
		}},
		"corporate.Auth": {200, `{"tokenRequestId":"r","acceptUrl":"https://a.example"}`, func(o ...monobank.Option) error {
			c, err := corporate.New(publicMaker{}, o...)
			require.NoError(t, err)

			return fails(c.AuthWithOptions(ctx, "", corporate.AuthOptions{}))
		}},
		"business.SendPayslipsToMobile": {200, `{"result":{"status":"ok","employeesSent":1}}`, func(o ...monobank.Option) error {
			return fails(business.New("tok", o...).SendPayslipsToMobile(ctx, "2026-01"))
		}},
	} {
		doer := monobank.WithHTTPDoer(doFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: tc.status, Header: http.Header{}, Request: r, Body: io.NopCloser(cutBody{strings.NewReader(tc.body)})}, nil
		}))
		assert.NoError(t, tc.call(doer), name)
	}
}

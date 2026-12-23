package personal_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

func paymentRequest() personal.PaymentCreateRequest {
	return personal.PaymentCreateRequest{
		ExternalID: "order-private", Receiver: personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: "0500000000"},
		Amount: money.New(15000, currency.UAH), Purpose: "private-purpose", CallbackURL: "https://example.test/private-callback",
	}
}

func paymentWire(t *testing.T, path, body, reply string) monobanktest.Responder {
	t.Helper()
	return monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/personal/payment/"+path, r.URL.RequestURI())
		assert.Equal(t, "test-token", r.Header.Get("X-Token"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, body, string(data))
		monobanktest.JSON(reply).RespondHTTP(w, r)
	})
}

func TestCreatePayment(t *testing.T) {
	const reply = `{"paymentId":"001","status":"awaiting_confirmation","expiresAt":"2026-12-15T10:03:00Z","payer":{"maskedPan":"masked","type":"personal"},"receiver":{"maskedName":"Recipient"}}`
	for _, tc := range []struct {
		name     string
		receiver personal.PaymentReceiver
		want     string
	}{
		{"phone", paymentRequest().Receiver, `{"type":"phone","phone":"0500000000"}`},
		{"card", personal.PaymentReceiver{Type: personal.PaymentReceiverCard, Card: "4111111111111111"}, `{"type":"card","card":"4111111111111111"}`},
		{"iban", personal.PaymentReceiver{Type: personal.PaymentReceiverIBAN, IBAN: "UA000000000000000000000000000", Name: "Company", Code: "12345678"}, `{"type":"iban","iban":"UA000000000000000000000000000","name":"Company","code":"12345678"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := `{"externalId":"order-private","receiver":` + tc.want + `,"amount":15000,"ccy":980,"purpose":"private-purpose","callbackUrl":"https://example.test/private-callback"}`
			srv := monobanktest.NewServer(t).WithPaymentCreate(paymentWire(t, "create", want, reply))
			req := paymentRequest()
			req.Receiver = tc.receiver
			got, err := personal.New("test-token", srv.Option()).CreatePayment(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, "001", got.PaymentID)
			assert.Equal(t, personal.PaymentAwaitingConfirmation, got.Status)
			assert.Equal(t, time.Date(2026, 12, 15, 10, 3, 0, 0, time.UTC), got.ExpiresAt)
			assert.Equal(t, personal.PaymentCardPersonal, got.Payer.Type)
			assert.Equal(t, "masked", got.Payer.MaskedPAN)
			assert.Equal(t, "Recipient", got.Receiver.MaskedName)
		})
	}
}

func TestPaymentAmounts(t *testing.T) {
	req := paymentRequest()
	req.Amount = money.Money{Minor: 100}
	req.CallbackURL = ""
	want := `{"externalId":"order-private","receiver":{"type":"phone","phone":"0500000000"},"amount":100,"purpose":"private-purpose"}`
	srv := monobanktest.NewServer(t).WithPaymentCreate(paymentWire(t, "create", want, `{"paymentId":"1"}`))
	client := personal.New("test-token", srv.Option())
	_, err := client.CreatePayment(t.Context(), req)
	require.NoError(t, err)
	for _, tc := range []struct {
		amount money.Money
		code   currency.Code
	}{
		{money.New(99, currency.UAH), 0},
		{money.New(100, currency.USD), 0},
		{money.New(100, currency.USD), currency.UAH},
		{money.New(100, currency.UAH), currency.USD},
	} {
		req.Amount, req.Currency = tc.amount, tc.code
		_, err = client.CreatePayment(t.Context(), req)
		require.ErrorIs(t, err, personal.ErrInvalidPaymentAmount)
	}
}

func TestPaymentStatusAndCancel(t *testing.T) {
	const body = `{"paymentId":"001"}`
	const reply = `{"paymentId":"001","externalId":"order","status":"partially_completed","amount":15000,"ccy":980,"purpose":"services",
 "receiver":{"type":"iban","masked":"UA****","maskedName":"Company"},
 "legs":[{"maskedPan":"one","amount":9000,"status":"success"},{"maskedPan":"two","amount":6000,"status":"failed"}],
 "expiresAt":"2026-12-15T10:03:00Z","modified":"2026-12-15T10:00:21.123456Z"}`
	s := monobanktest.NewServer(t).
		WithPaymentStatus(paymentWire(t, "status", body, reply)).
		WithPaymentCancel(paymentWire(t, "cancel", body, `{"paymentId":"001","status":"cancelled","ccy":980,"amount":15000}`))
	c := personal.New("test-token", s.Option())
	got, err := c.PaymentStatus(t.Context(), "001")
	require.NoError(t, err)
	assert.Equal(t, "001", got.PaymentID)
	assert.Equal(t, "order", got.ExternalID)
	assert.Equal(t, "services", got.Purpose)
	assert.Equal(t, personal.PaymentPartiallyCompleted, got.Status)
	assert.Equal(t, money.New(15000, currency.UAH), got.Amount)
	assert.Equal(t, personal.PaymentStatusReceiver{Type: personal.PaymentReceiverIBAN, Masked: "UA****", MaskedName: "Company"}, got.Receiver)
	require.Len(t, got.Legs, 2)
	assert.Equal(t, money.New(9000, currency.UAH), got.Legs[0].Amount)
	assert.Equal(t, money.New(6000, currency.UAH), got.Legs[1].Amount)
	assert.Equal(t, "two", got.Legs[1].MaskedPAN)
	assert.Equal(t, personal.PaymentLegFailed, got.Legs[1].Status)
	assert.Equal(t, 123456000, got.Modified.Nanosecond())
	assert.Equal(t, 3, got.ExpiresAt.Minute())
	cancelled, err := c.CancelPayment(t.Context(), "001")
	require.NoError(t, err)
	assert.Equal(t, personal.PaymentCancelled, cancelled.Status)
	assert.Equal(t, got.Amount, cancelled.Amount)
}

func TestPaymentCallbackJSON(t *testing.T) {
	var got personal.PaymentStatus
	require.NoError(t, json.Unmarshal([]byte(`{"ccy":840,"status":"future","legs":[{"amount":1,"status":"new"}]}`), &got))
	assert.Equal(t, personal.PaymentState("future"), got.Status)
	require.Len(t, got.Legs, 1)
	assert.Equal(t, personal.PaymentLegState("new"), got.Legs[0].Status)
	assert.Equal(t, money.New(1, currency.USD), got.Legs[0].Amount)
	require.Error(t, json.Unmarshal([]byte(`{"amount":1.25}`), &got))
}

func TestPaymentErrors(t *testing.T) {
	for _, status := range []int{400, 403, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			failure := monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				monobanktest.Error(status, "refused").RespondHTTP(w, r)
			})
			s := monobanktest.NewServer(t).WithPaymentCreate(failure).WithPaymentStatus(failure).WithPaymentCancel(failure)
			c := personal.New("test-token", s.Option(), monobank.WithRetry(3, time.Millisecond, time.Millisecond))
			_, create := c.CreatePayment(t.Context(), paymentRequest())
			_, read := c.PaymentStatus(t.Context(), "001")
			_, cancel := c.CancelPayment(t.Context(), "001")
			for _, err := range []error{create, read, cancel} {
				var apiErr *monobank.APIError
				require.ErrorAs(t, err, &apiErr)
				assert.Equal(t, status, apiErr.StatusCode)
				assert.Equal(t, "refused", apiErr.ErrorDescription)
				if status == 403 {
					assert.ErrorIs(t, err, monobank.ErrForbidden)
				}
			}
			assert.EqualValues(t, 3, calls.Load())
			ctx, stop := context.WithCancel(t.Context())
			stop()
			_, err := c.CreatePayment(ctx, paymentRequest())
			assert.ErrorIs(t, err, context.Canceled)
			assert.EqualValues(t, 3, calls.Load())
		})
	}
}

func TestPaymentRedaction(t *testing.T) {
	req := paymentRequest()
	req.Receiver.Card = "private-card"
	req.Receiver.IBAN = "private-account"
	req.Receiver.Code = "private-code"
	req.Receiver.Name = "private-name"
	created := personal.PaymentCreateResponse{PaymentID: "private-id", Payer: personal.PaymentPayer{MaskedPAN: "private-pan"}, Receiver: personal.PaymentReceiverInfo{MaskedName: "private-name"}}
	status := personal.PaymentStatus{PaymentID: "private-id", ExternalID: req.ExternalID, Purpose: req.Purpose,
		Receiver: personal.PaymentStatusReceiver{Masked: "private-number", MaskedName: "private-name"},
		Legs:     personal.PaymentLegs{{MaskedPAN: "private-pan"}}}
	for _, value := range []any{req, req.Receiver, created, created.Payer, created.Receiver, status, status.Receiver, status.Legs[0], status.Legs} {
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("test", "payment", value)
		slog.New(slog.NewTextHandler(&buf, nil)).Info("test", "payment", value)
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
			fmt.Fprintf(&buf, verb, value)
			fmt.Fprintf(&buf, verb, struct{ V any }{value})
		}
		assert.NotContains(t, buf.String(), "private")
		assert.NotContains(t, buf.String(), req.Receiver.Phone)
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		assert.True(t, strings.Contains(string(raw), "private"), "wire JSON must retain the original data")
	}
}

// Both handlers write the legs as a group keyed by index; without
// LogValue on the slice slog would print the card masks.
func TestPaymentLegs_LogValueUnderEveryHandler(t *testing.T) {
	legs := personal.PaymentLegs{
		{MaskedPAN: "444111******1111", Status: personal.PaymentLegSuccess},
		{MaskedPAN: "444111******2222", Status: personal.PaymentLegFailed},
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", legs)
	var rec struct {
		V map[string]map[string]string `json:"v"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), buf.String())
	assert.Equal(t, map[string]map[string]string{"0": {"status": "success"}, "1": {"status": "failed"}}, rec.V)

	buf.Reset()
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "v", legs)
	assert.Contains(t, buf.String(), "v.0.status=success v.1.status=failed")
	assert.NotContains(t, buf.String(), "444111")
}

// The wire strings are copied from the spec's enums.
func TestPaymentConstants(t *testing.T) {
	for want, got := range map[string]personal.PaymentReceiverType{
		"iban":  personal.PaymentReceiverIBAN,
		"card":  personal.PaymentReceiverCard,
		"phone": personal.PaymentReceiverPhone,
	} {
		assert.Equal(t, want, string(got))
	}
	for want, got := range map[string]personal.PaymentState{
		"awaiting_confirmation": personal.PaymentAwaitingConfirmation,
		"confirmed":             personal.PaymentConfirmed,
		"processing":            personal.PaymentProcessing,
		"success":               personal.PaymentSuccess,
		"partially_completed":   personal.PaymentPartiallyCompleted,
		"failed":                personal.PaymentFailed,
		"declined":              personal.PaymentDeclined,
		"expired":               personal.PaymentExpired,
		"cancelled":             personal.PaymentCancelled,
	} {
		assert.Equal(t, want, string(got))
	}
	for want, got := range map[string]personal.PaymentCardType{
		"iron":     personal.PaymentCardIron,
		"platinum": personal.PaymentCardPlatinum,
		"personal": personal.PaymentCardPersonal,
		"other":    personal.PaymentCardOther,
	} {
		assert.Equal(t, want, string(got))
	}
	for want, got := range map[string]personal.PaymentLegState{
		"planned":    personal.PaymentLegPlanned,
		"processing": personal.PaymentLegProcessing,
		"success":    personal.PaymentLegSuccess,
		"failed":     personal.PaymentLegFailed,
	} {
		assert.Equal(t, want, string(got))
	}
}

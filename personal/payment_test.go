package personal_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

func TestCreatePayment_account(t *testing.T) {
	const want = `{"externalId":"order-private","account":"kKGVoZuHWzqVoZuH","receiver":{"type":"card","card":"4111111111111111"},
 "amount":15000,"ccy":980,"purpose":"private-purpose","callbackUrl":"https://example.test/private-callback"}`
	for wire, typ := range map[string]personal.PaymentCardType{
		"white":  personal.PaymentCardWhite,
		"fop":    personal.PaymentCardFOP,
		"future": "future",
	} {
		t.Run(wire, func(t *testing.T) {
			reply := `{"paymentId":"001","status":"awaiting_confirmation","payer":{"type":"` + wire + `"}}`
			srv := monobanktest.NewServer(t).WithPaymentCreate(paymentWire(t, "create", want, reply))
			req := paymentRequest()
			req.Account = "kKGVoZuHWzqVoZuH"
			req.Receiver = personal.PaymentReceiver{Type: personal.PaymentReceiverCard, Card: "4111111111111111"}
			got, err := personal.New("test-token", srv.Option()).CreatePayment(t.Context(), req)
			require.NoError(t, err)
			assert.Equal(t, typ, got.Payer.Type)
		})
	}
}

// Without Account the body is byte for byte the one sent before the field
// existed: no "account" key, not even an empty one.
func TestCreatePayment_accountUnset(t *testing.T) {
	const want = `{"externalId":"order-private","receiver":{"type":"phone","phone":"0500000000"},"amount":15000,"ccy":980,"purpose":"private-purpose","callbackUrl":"https://example.test/private-callback"}`
	srv := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, want, string(data))
		monobanktest.JSON(`{"paymentId":"001","status":"awaiting_confirmation"}`).RespondHTTP(w, r)
	}))
	_, err := personal.New("test-token", srv.Option()).CreatePayment(t.Context(), paymentRequest())
	require.NoError(t, err)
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
	refusing := personal.New("test-token", nothingSent(t))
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
		_, err = refusing.CreatePayment(t.Context(), req)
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

	// A field the caller can do without never fails the decode.
	require.NoError(t, json.Unmarshal([]byte(`{"paymentId":"001","status":"success","externalId":1,"amount":1.25,"ccy":980,
 "purpose":[],"receiver":"x","legs":[{"maskedPan":1,"amount":"9","status":"success"},"x",{"amount":5,"status":null}],
 "expiresAt":"soon","modified":1765792821}`), &got))
	assert.Equal(t, personal.PaymentStatus{
		PaymentID: "001", Status: personal.PaymentSuccess, Amount: money.New(0, currency.UAH), Currency: currency.UAH,
		Legs: personal.PaymentLegs{
			{Amount: money.New(0, currency.UAH), Status: personal.PaymentLegSuccess},
			{Amount: money.New(0, currency.UAH)},
			{Amount: money.New(5, currency.UAH)},
		},
	}, got)
	require.NoError(t, json.Unmarshal([]byte(`{"paymentId":"001","ccy":"x","legs":{},"expiresAt":null,"modified":null}`), &got))
	assert.Equal(t, personal.PaymentStatus{PaymentID: "001"}, got)
	for _, body := range []string{`{"paymentId":1}`, `{"status":1}`, `[]`} {
		require.Error(t, json.Unmarshal([]byte(body), &got), body)
	}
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
	req.Account = "private-source-account"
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

// nothingSent points a client at a server that fails the test on any
// request.
func nothingSent(t *testing.T) monobank.Option {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("a request was sent: %s %s", r.Method, r.URL.Path)
	}))
	t.Cleanup(srv.Close)

	return monobank.WithBaseURL(srv.URL)
}

func TestCreatePayment_externalIDLength(t *testing.T) {
	req := paymentRequest()
	// The limit counts characters, not bytes.
	req.ExternalID = strings.Repeat("ї", 50)
	s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(`{"paymentId":"001"}`))
	_, err := personal.New("test-token", s.Option()).CreatePayment(t.Context(), req)
	require.NoError(t, err)

	req.ExternalID += "x"
	_, err = personal.New("test-token", nothingSent(t)).CreatePayment(t.Context(), req)
	require.ErrorIs(t, err, personal.ErrInvalidExternalID)
	assert.NotContains(t, err.Error(), req.ExternalID)
}

func TestCreatePayment_callbackURL(t *testing.T) {
	const base = "https://example.test/s3cret"
	longest := base + strings.Repeat("a", 2000-len(base))
	// The limit counts characters, not bytes.
	longestCyrillic := base + strings.Repeat("ї", 2000-len(base))
	req := paymentRequest()
	s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(`{"paymentId":"001"}`))
	accepting := personal.New("test-token", s.Option())
	for _, address := range []string{"", base, longest, longestCyrillic, "http://localhost:8080/s3cret", "http://127.0.0.1/s3cret"} {
		req.CallbackURL = address
		_, err := accepting.CreatePayment(t.Context(), req)
		require.NoError(t, err, address)
	}

	refusing := personal.New("test-token", nothingSent(t))
	for _, tc := range []struct {
		name, address string
		want          error
	}{
		{"http", "http://example.test/s3cret", personal.ErrInsecureCallback},
		{"other scheme", "ftp://example.test/s3cret", personal.ErrInvalidCallback},
		{"relative", "/s3cret", personal.ErrInvalidCallback},
		{"unparsable", base + "%zz", personal.ErrInvalidCallback},
		{"userinfo", "https://s3cret@example.test/", personal.ErrInvalidCallback},
		{"fragment", base + "#x", personal.ErrInvalidCallback},
		{"too long", longest + "a", personal.ErrInvalidCallback},
		{"too long, not ASCII", longestCyrillic + "ї", personal.ErrInvalidCallback},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := paymentRequest()
			req.CallbackURL = tc.address
			_, err := refusing.CreatePayment(t.Context(), req)
			require.ErrorIs(t, err, tc.want)
			assert.NotContains(t, err.Error(), "s3cret")
			assert.NotContains(t, err.Error(), "example.test")
		})
	}
}

func TestPayment_emptyID(t *testing.T) {
	c := personal.New("test-token", nothingSent(t))
	_, err := c.PaymentStatus(t.Context(), "")
	require.ErrorIs(t, err, personal.ErrEmptyID)
	_, err = c.CancelPayment(t.Context(), "")
	require.ErrorIs(t, err, personal.ErrEmptyID)
}

// A {} answer to status and cancel is a zero PaymentStatus, as the godoc
// says.
func TestPayment_emptyObject(t *testing.T) {
	s := monobanktest.NewServer(t).WithPaymentStatus(monobanktest.JSON(`{}`)).WithPaymentCancel(monobanktest.JSON(`{}`))
	c := personal.New("test-token", s.Option())
	got, err := c.PaymentStatus(t.Context(), "001")
	require.NoError(t, err)
	assert.Equal(t, personal.PaymentStatus{}, *got)
	got, err = c.CancelPayment(t.Context(), "001")
	require.NoError(t, err)
	assert.Equal(t, personal.PaymentStatus{}, *got)
}

// Once the bank has created the payment, a field that is not what the
// spec says must not cost the caller the payment ID.
func TestCreatePayment_malformedOptionalFields(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want personal.PaymentCreateResponse
	}{
		"wrong types": {`{"paymentId":"001","status":"awaiting_confirmation","expiresAt":1765792980,"payer":"x","receiver":[],"modified":1}`,
			personal.PaymentCreateResponse{}},
		"null": {`{"paymentId":"001","status":"awaiting_confirmation","expiresAt":null,"payer":null,"receiver":null}`,
			personal.PaymentCreateResponse{}},
		"inside objects": {`{"paymentId":"001","status":"awaiting_confirmation","expiresAt":"soon",
 "payer":{"maskedPan":4,"type":"iron"},"receiver":{"maskedName":{}}}`,
			personal.PaymentCreateResponse{Payer: personal.PaymentPayer{Type: personal.PaymentCardIron}}},
	} {
		t.Run(name, func(t *testing.T) {
			s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(tc.body))
			got, err := personal.New("test-token", s.Option()).CreatePayment(t.Context(), paymentRequest())
			require.NoError(t, err)
			tc.want.PaymentID, tc.want.Status = "001", personal.PaymentAwaitingConfirmation
			assert.Equal(t, tc.want, *got)
		})
	}
}

// A 200 the SDK cannot take a payment ID from is an error that says the
// payment may exist.
func TestCreatePayment_undecodableAnswer(t *testing.T) {
	const unknown = "outcome is unknown"
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"not JSON":         {`<html>`, nil},
		"not an object":    {`[]`, nil},
		"cut short":        {`{"paymentId":"0`, nil},
		"no paymentId":     {`{"status":"awaiting_confirmation"}`, nil},
		"numeric ID":       {`{"paymentId":1}`, nil},
		"empty":            {``, monobank.ErrEmptyResponse},
		"over the limit":   {`{"paymentId":"` + strings.Repeat("0", 200) + `"}`, monobank.ErrResponseTooLarge},
		"connection broke": {`{"paymentId":`, io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
				if name == "connection broke" {
					w.Header().Set("Content-Length", "100")
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			c := personal.New("test-token", s.Option(), monobank.WithMaxResponseSize(100))
			got, err := c.CreatePayment(t.Context(), paymentRequest())
			assert.Nil(t, got)
			require.ErrorContains(t, err, unknown)
			if tc.want != nil {
				assert.ErrorIs(t, err, tc.want)
			}
		})
	}

	// A refusal is a known outcome.
	s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.Error(http.StatusBadRequest, "duplicate externalId"))
	_, err := personal.New("test-token", s.Option()).CreatePayment(t.Context(), paymentRequest())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), unknown)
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

func TestCreatePaymentRejectsBlankAccount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("blank account reached the bank") }))
	defer srv.Close()
	c := personal.New("test-token", monobank.WithBaseURL(srv.URL))
	defer c.Close()
	p := paymentRequest()
	p.Account = " \t\u00a0"
	out, err := c.CreatePayment(t.Context(), p)
	require.ErrorIs(t, err, personal.ErrEmptyID)
	assert.Nil(t, out)
}

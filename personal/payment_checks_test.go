package personal_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/monobanktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
)

const specIBAN = "UA213223130000026007233566001" // the example of the spec

// The formats are the descriptions of ClientPaymentReceiver in the spec
// (v261218): type is iban, card or phone; "заповнюється лише поле, що
// відповідає type"; "UA + 27 цифр"; "лише цифри, до 20"; "13–19 цифр,
// контрольна цифра Луна"; "0XXXXXXXXX або 380XXXXXXXXX".
func TestCreatePayment_receiver(t *testing.T) {
	iban := func(v string) personal.PaymentReceiver {
		return personal.PaymentReceiver{Type: personal.PaymentReceiverIBAN, IBAN: v}
	}
	code := func(v string) personal.PaymentReceiver {
		return personal.PaymentReceiver{Type: personal.PaymentReceiverIBAN, IBAN: specIBAN, Code: v}
	}
	card := func(v string) personal.PaymentReceiver {
		return personal.PaymentReceiver{Type: personal.PaymentReceiverCard, Card: v}
	}
	phone := func(v string) personal.PaymentReceiver {
		return personal.PaymentReceiver{Type: personal.PaymentReceiverPhone, Phone: v}
	}
	accepted := []personal.PaymentReceiver{
		iban(specIBAN), code("12345678"), code("1"), code(strings.Repeat("9", 20)),
		{Type: personal.PaymentReceiverIBAN, IBAN: specIBAN, Name: "ТОВ Ромашка"},
		// The check digits were computed outside the SDK.
		card("4441111111111112"), card("4111111111111111"),
		// Well-known test numbers in which doubling goes over 9.
		card("5555555555554444"), card("378282246310005"),
		card("4111111111119"),       // 13 digits
		card("4111111111111111110"), // 19 digits
		phone("380501234567"), phone("0501234567"),
	}
	refused := []personal.PaymentReceiver{
		{}, {Phone: "0501234567"}, {Type: "wallet", Phone: "0501234567"}, {Type: "IBAN", IBAN: specIBAN},
		{Type: personal.PaymentReceiverIBAN}, {Type: personal.PaymentReceiverCard}, {Type: personal.PaymentReceiverPhone},

		iban("UA12"), iban(specIBAN[2:]), iban(specIBAN[:28]), iban(specIBAN + "1"), iban("ua" + specIBAN[2:]), iban("PL" + specIBAN[2:]),
		iban(specIBAN[:28] + "A"), iban(specIBAN[:28] + "١"), iban(specIBAN[:27] + "١"), iban(" " + specIBAN), iban(specIBAN[:28] + " "),
		code(strings.Repeat("9", 21)), code("1234567a"), code(" 12345678"), code("1234 5678"), code("١٢٣"),

		card("4441111111111111"),     // the wrong check digit
		card("411111111117"),         // 12 digits, right check digit
		card("41111111111111111115"), // 20 digits, right check digit
		card("4111 1111 1111 1111"), card("4111-1111-1111-1111"), card("411111111111111a"), card("0"),

		phone("+380501234567"), phone("38050123456"), phone("3805012345678"), phone("050123456"), phone("05012345678"),
		phone("1501234567"), phone("381501234567"), phone("380 50 123 45 67"), phone("050123456a"),

		// The details of another kind beside the right ones.
		{Type: personal.PaymentReceiverPhone, Phone: "0501234567", Card: "4111111111111111"},
		{Type: personal.PaymentReceiverPhone, Phone: "0501234567", IBAN: specIBAN},
		{Type: personal.PaymentReceiverPhone, Phone: "0501234567", Name: "MARKname"},
		{Type: personal.PaymentReceiverCard, Card: "4111111111111111", Phone: "0501234567"},
		{Type: personal.PaymentReceiverCard, Card: "4111111111111111", IBAN: specIBAN},
		{Type: personal.PaymentReceiverCard, Card: "4111111111111111", Code: "12345678"},
		{Type: personal.PaymentReceiverIBAN, IBAN: specIBAN, Card: "4111111111111111"},
		{Type: personal.PaymentReceiverIBAN, IBAN: specIBAN, Phone: "0501234567"},
	}

	s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(`{"paymentId":"001"}`))
	accepting := personal.New("test-token", s.Option())
	for _, r := range accepted {
		req := paymentRequest()
		req.Receiver = r
		_, err := accepting.CreatePayment(t.Context(), req)
		assert.NoError(t, err, "%s %s %s %s", r.IBAN, r.Code, r.Card, r.Phone)
	}
	refusing := personal.New("test-token", nothingSent(t))
	for _, r := range refused {
		req := paymentRequest()
		req.Receiver = r
		out, err := refusing.CreatePayment(t.Context(), req)
		if !assert.ErrorIs(t, err, personal.ErrInvalidReceiver, "%s|%s|%s|%s|%s", r.Type, r.IBAN, r.Code, r.Card, r.Phone) {
			continue
		}
		assert.Nil(t, out)
		for _, v := range []string{r.IBAN, r.Code, r.Card, r.Phone, r.Name} {
			if len(v) > 4 {
				assert.NotContains(t, err.Error(), v)
			}
		}
	}
}

// The spec: purpose has minLength 3 and maxLength 420. JSON Schema counts
// characters.
func TestCreatePayment_purpose(t *testing.T) {
	s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(`{"paymentId":"001"}`))
	accepting := personal.New("test-token", s.Option())
	refusing := personal.New("test-token", nothingSent(t))
	for _, purpose := range []string{"їжа", strings.Repeat("ї", 420), " a "} {
		req := paymentRequest()
		req.Purpose = purpose
		_, err := accepting.CreatePayment(t.Context(), req)
		require.NoError(t, err)
	}
	for _, purpose := range []string{"", "їж", strings.Repeat("ї", 421), "     ", "\t\n\u00a0\u00a0"} {
		req := paymentRequest()
		req.Purpose = purpose
		out, err := refusing.CreatePayment(t.Context(), req)
		require.ErrorIs(t, err, personal.ErrInvalidPurpose, "%q", purpose)
		assert.Nil(t, out)
		assert.NotContains(t, err.Error(), "ї")
	}
}

// With an id the payment is known, whatever the other fields hold.
func TestCreatePayment_keepsThePaymentID(t *testing.T) {
	for body, id := range map[string]string{
		`{"paymentId":"001"}`:                             "001",
		`{"paymentId":"001","status":null}`:               "001",
		`{"paymentId":"001","status":7}`:                  "001",
		`{"paymentId":"001","status":{"a":1}}`:            "001",
		`{"paymentId":2026121500012345,"status":"other"}`: "2026121500012345",
	} {
		s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(body))
		got, err := personal.New("test-token", s.Option()).CreatePayment(t.Context(), paymentRequest())
		require.NoError(t, err, body)
		assert.Equal(t, id, got.PaymentID, body)
	}
}

// Without an id the call is an error that says the outcome is unknown, and
// what could be read comes with it.
func TestCreatePayment_withoutPaymentID(t *testing.T) {
	for _, id := range []string{``, `"paymentId":null,`, `"paymentId":"",`, `"paymentId":" \t",`, `"paymentId":[],`} {
		s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(`{` + id + `"status":"awaiting_confirmation"}`))
		got, err := personal.New("test-token", s.Option()).CreatePayment(t.Context(), paymentRequest())
		require.ErrorContains(t, err, "outcome is unknown", id)
		assert.True(t, monobank.MayHaveBeenDone(err))
		require.ErrorIs(t, err, monobank.ErrEmptyResponse, id)
		require.NotNil(t, got, id)
		assert.Equal(t, personal.PaymentAwaitingConfirmation, got.Status)
	}
	s := monobanktest.NewServer(t).WithPaymentCreate(monobanktest.JSON(`null`))
	_, err := personal.New("test-token", s.Option()).CreatePayment(t.Context(), paymentRequest())
	require.ErrorContains(t, err, "outcome is unknown")
	assert.True(t, monobank.MayHaveBeenDone(err))
}

// Status and cancel need the id and the status. What could be read comes
// with the error. After a cancel the error also says not to repeat it.
func TestPayment_incompleteStatus(t *testing.T) {
	const cancelled = "the payment may be cancelled"
	for name, tc := range map[string]struct {
		body    string
		missing string
		want    personal.PaymentStatus
	}{
		"object":       {`{}`, "paymentId", personal.PaymentStatus{}},
		"null":         {`null`, "paymentId", personal.PaymentStatus{}},
		"no id":        {`{"status":"cancelled"}`, "paymentId", personal.PaymentStatus{Status: personal.PaymentCancelled}},
		"blank id":     {`{"paymentId":" ","status":"cancelled"}`, "paymentId", personal.PaymentStatus{PaymentID: " ", Status: personal.PaymentCancelled}},
		"no status":    {`{"paymentId":"001","purpose":"p"}`, "status", personal.PaymentStatus{PaymentID: "001", Purpose: "p"}},
		"null status":  {`{"paymentId":"001","status":null}`, "status", personal.PaymentStatus{PaymentID: "001"}},
		"blank status": {`{"paymentId":"001","status":""}`, "status", personal.PaymentStatus{PaymentID: "001"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := monobanktest.NewServer(t).WithPaymentStatus(monobanktest.JSON(tc.body)).WithPaymentCancel(monobanktest.JSON(tc.body))
			c := personal.New("test-token", s.Option())

			got, err := c.PaymentStatus(t.Context(), "001")
			require.ErrorIs(t, err, monobank.ErrEmptyResponse)
			assert.NotContains(t, err.Error(), cancelled)
			assert.False(t, monobank.MayHaveBeenDone(err))
			if tc.body == "null" {
				assert.ErrorContains(t, err, "the answer is null")
			} else {
				assert.ErrorContains(t, err, "no "+tc.missing)
				require.NotNil(t, got)
				assert.Equal(t, tc.want, *got)
			}

			got, err = c.CancelPayment(t.Context(), "001")
			require.ErrorIs(t, err, monobank.ErrEmptyResponse)
			assert.ErrorContains(t, err, "no "+tc.missing)
			assert.ErrorContains(t, err, cancelled)
			assert.True(t, monobank.MayHaveBeenDone(err))
			require.NotNil(t, got)
			assert.Equal(t, tc.want, *got)
		})
	}
}

// A cancel answered with 200 and a body that cannot be read may have
// worked. A refusal is a known outcome.
func TestCancelPayment_unreadableAnswer(t *testing.T) {
	const cancelled = "the payment may be cancelled"
	for name, body := range map[string]string{"empty": ``, "not JSON": `<html>`, "cut short": `{"paymentId":"0`, "status type": `{"paymentId":"001","status":7}`} {
		t.Run(name, func(t *testing.T) {
			s := monobanktest.NewServer(t).WithPaymentCancel(monobanktest.ResponderFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, body)
			}))
			got, err := personal.New("test-token", s.Option()).CancelPayment(t.Context(), "001")
			require.ErrorContains(t, err, cancelled)
			assert.True(t, monobank.MayHaveBeenDone(err))
			assert.Nil(t, got)
			if body == "" {
				assert.ErrorIs(t, err, monobank.ErrEmptyResponse)
			}
		})
	}
	s := monobanktest.NewServer(t).WithPaymentCancel(monobanktest.Error(http.StatusBadRequest, "payment not found"))
	_, err := personal.New("test-token", s.Option()).CancelPayment(t.Context(), "001")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), cancelled)
	assert.False(t, monobank.MayHaveBeenDone(err))
}

// States and receiver kinds the spec does not list still decode.
func TestPaymentStatusAndCancel_numericPaymentID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"paymentId":2026121500012345678,"status":"processing"}`))
	}))
	t.Cleanup(srv.Close)
	c := personal.New("test-token", monobank.WithBaseURL(srv.URL))
	for name, call := range map[string]func(context.Context, string) (*personal.PaymentStatus, error){
		"PaymentStatus": c.PaymentStatus, "CancelPayment": c.CancelPayment,
	} {
		got, err := call(t.Context(), "2026121500012345678")
		require.NoError(t, err, name)
		assert.Equal(t, "2026121500012345678", got.PaymentID, name)
	}
}

func TestPaymentStatus_unknownValues(t *testing.T) {
	s := monobanktest.NewServer(t).WithPaymentStatus(monobanktest.JSON(
		`{"paymentId":"001","status":"on_review","receiver":{"type":"wallet"},"legs":[{"status":"held"}]}`))
	got, err := personal.New("test-token", s.Option()).PaymentStatus(t.Context(), "001")
	require.NoError(t, err)
	assert.EqualValues(t, "on_review", got.Status)
	assert.EqualValues(t, "wallet", got.Receiver.Type)
	assert.EqualValues(t, "held", got.Legs[0].Status)
}

// PaymentStatus only reads, so it is repeated as a GET is; a cancel is not.
func TestPaymentStatus_retriedLikeARead(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"paymentId":"001"}`, string(body))
			if hits.Add(1) < 3 {
				w.WriteHeader(status)

				return
			}
			_, _ = io.WriteString(w, `{"paymentId":"001","status":"success"}`)
		}))
		defer srv.Close()
		c := personal.New("test-token", monobank.WithBaseURL(srv.URL), monobank.WithRetry(3, time.Millisecond, time.Millisecond))

		ctx, track := notsent.Track(t.Context())
		got, err := c.PaymentStatus(ctx, "001")
		require.NoError(t, err, status)
		assert.Equal(t, personal.PaymentSuccess, got.Status)
		assert.EqualValues(t, 3, hits.Load(), status)
		assert.False(t, track.Unsettled())

		hits.Store(0)
		_, err = c.CancelPayment(t.Context(), "001")
		require.Error(t, err)
		assert.EqualValues(t, 1, hits.Load(), status)
	}
}

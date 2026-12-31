package business

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

func TestSearchSalaryRegistryRecipients(t *testing.T) {
	const response = `{
		"registryId":"private-id","registryReference":null,"registryState":"DONE",
		"recipients":[
			{"id":"private-1","fullName":"private-name","inn":null,"documentType":"OLD_PASSPORT",
			"documentNumber":"private-num","documentSeries":"АБ","iban":"private-iban",
			"amount":1100000,"status":"REVERSED","receiptId":"private-receipt","errors":[]},
			{"id":"private-2","fullName":null,"inn":"private-inn","documentType":null,
			"documentNumber":null,"documentSeries":null,"iban":null,"amount":null,
			"status":"FAILED","receiptId":null,"errors":[{"description":"private-text"}]}]}`
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/ext/v2/payments/salary/registries/recipients/search", r.URL.Path)
		assert.Equal(t, "test-token", r.Header.Get("X-Token"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"registryId":"`+testRegistryID+`","documentType":"OLD_PASSPORT","documentNumber":"private-num","documentSeries":"АБ"}`, string(body))
		_, _ = w.Write([]byte(response))
	})
	in := SearchSalaryRegistryRecipientRequest{RegistryID: testRegistryID, DocumentType: OldPassport, DocumentNumber: "private-num", DocumentSeries: "АБ"}
	out, err := c.SearchSalaryRegistryRecipients(context.Background(), &in)
	require.NoError(t, err)
	require.Len(t, out.Recipients, 2)
	assert.Equal(t, RecipientPaymentReversed, out.Recipients[0].Status)
	assert.Equal(t, RegistryStateDone, out.RegistryState)
	require.NotNil(t, out.Recipients[0].Amount)
	assert.Equal(t, int64(1100000), *out.Recipients[0].Amount)
	assert.Nil(t, out.Recipients[1].Amount)
	require.Len(t, out.Recipients[1].Errors, 1)
	body, err := json.Marshal(out)
	require.NoError(t, err)
	assert.JSONEq(t, response, string(body))
	for _, v := range []slog.LogValuer{in, out, out.Recipients[0], out.Recipients[1], out.Recipients[1].Errors[0]} {
		assert.NotContains(t, fmt.Sprintf("%v %+v %#v", v, v, v), "private-")
		assert.NotContains(t, v.LogValue().String(), "private-")
		// The request carries a registry id in the form the call accepts, which
		// has no "private-" in it.
		assert.NotContains(t, fmt.Sprintf("%v %+v %#v", v, v, v), testRegistryID)
		assert.NotContains(t, v.LogValue().String(), testRegistryID)
	}
}

// The spec says nothing of a control character in a document, and the search
// only reads, so the bank decides, as with the other lookups.
func TestSearchSalaryRegistryRecipients_controlCharacterIsSent(t *testing.T) {
	var sent map[string]string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&sent))
		_, _ = io.WriteString(w, `{"registryState":"DONE","recipients":[]}`)
	})
	in := SearchSalaryRegistryRecipientRequest{RegistryReference: "r", DocumentType: OldPassport, DocumentNumber: "12\n34", DocumentSeries: "А\x00Б"}
	_, err := c.SearchSalaryRegistryRecipients(t.Context(), &in)
	require.NoError(t, err)
	assert.Equal(t, "12\n34", sent["documentNumber"])
	assert.Equal(t, "А\x00Б", sent["documentSeries"])

	// What names nobody is refused as before, and a write refuses the character.
	in.DocumentNumber = "\n"
	_, err = c.SearchSalaryRegistryRecipients(t.Context(), &in)
	require.ErrorIs(t, err, ErrInvalidRequest)
	for _, person := range []CreateContactRequest{
		{DocumentType: OldPassport, DocumentNumber: "12\n34"},
		{DocumentType: OldPassport, DocumentNumber: "1234", DocumentSeries: "А\x00Б"},
	} {
		require.ErrorIs(t, c.CreateContact(t.Context(), &person), ErrInvalidRequest)
	}
}

func TestSearchSalaryRegistryRecipientsErrors(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"registryReference":"ref","inn":"0123456789"}`, string(body))
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"errorCode":"RECIPIENT_NOT_FOUND","errorDescription":"not found"}`))
	})
	out, err := c.SearchSalaryRegistryRecipients(context.Background(), nil)
	require.ErrorIs(t, err, ErrNilRequest)
	assert.Nil(t, out)
	in := SearchSalaryRegistryRecipientRequest{RegistryReference: "ref", INN: "0123456789"}
	out, err = c.SearchSalaryRegistryRecipients(context.Background(), &in)
	assert.Nil(t, out)
	require.ErrorIs(t, err, monobank.ErrNotFound)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "RECIPIENT_NOT_FOUND", apiErr.ErrorCode)
}

// The wire strings come from the corp-api spec
// (https://corp-api.monobank.ua/client-specification.yaml): the
// registryState enum of SalaryRegistryRecipientSearchResponse and the
// status enum of SalaryRegistryRecipient.
func TestRecipientSearchEnumWireValues(t *testing.T) {
	registry := []struct {
		got  RegistryState
		wire string
	}{
		{RegistryStateInProgress, "IN_PROGRESS"},
		{RegistryStateDone, "DONE"},
		{RegistryStateRejected, "REJECTED"},
	}
	for _, c := range registry {
		assert.Equal(t, c.wire, string(c.got))
	}
	payment := []struct {
		got  RecipientPaymentStatus
		wire string
	}{
		{RecipientPaymentInProgress, "IN_PROGRESS"},
		{RecipientPaymentDone, "DONE"},
		{RecipientPaymentReversed, "REVERSED"},
		{RecipientPaymentFailed, "FAILED"},
	}
	for _, c := range payment {
		assert.Equal(t, c.wire, string(c.got))
	}
}

func TestRecipientSearchEnumDecode(t *testing.T) {
	var out SalaryRegistryRecipientSearchResponse
	for wire, want := range map[string]RegistryState{
		"IN_PROGRESS": RegistryStateInProgress,
		"DONE":        RegistryStateDone,
		"REJECTED":    RegistryStateRejected,
		// A value the spec does not list yet must still decode.
		"ON_HOLD": "ON_HOLD",
	} {
		require.NoError(t, json.Unmarshal([]byte(`{"registryState":"`+wire+`"}`), &out))
		assert.Equal(t, want, out.RegistryState, wire)
	}
	var rec SalaryRegistryRecipient
	for wire, want := range map[string]RecipientPaymentStatus{
		"IN_PROGRESS": RecipientPaymentInProgress,
		"DONE":        RecipientPaymentDone,
		"REVERSED":    RecipientPaymentReversed,
		"FAILED":      RecipientPaymentFailed,
		"CANCELLED":   "CANCELLED",
	} {
		require.NoError(t, json.Unmarshal([]byte(`{"status":"`+wire+`"}`), &rec))
		assert.Equal(t, want, rec.Status, wire)
	}
}

func TestRecipientSearchRetry(t *testing.T) {
	for _, status := range []int{503, 429} {
		var calls atomic.Int32
		_, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"registryReference":"ref","inn":"3096889974"}`, string(body))
			assert.Empty(t, r.Header.Get("Idempotency-Key"))
			if calls.Add(1) == 1 {
				w.WriteHeader(status)
				return
			}
			fmt.Fprint(w, `{"registryState":"DONE","recipients":[]}`)
		})
		c := New("test", monobank.WithBaseURL(srv.URL), monobank.WithRetry(3, time.Millisecond, time.Millisecond))
		ctx, track := notsent.Track(t.Context())
		result, err := c.SearchSalaryRegistryRecipients(ctx, &SearchSalaryRegistryRecipientRequest{RegistryReference: "ref", INN: testINN})
		require.NoError(t, err)
		assert.Equal(t, RegistryStateDone, result.RegistryState)
		assert.EqualValues(t, 2, calls.Load())
		assert.False(t, track.Unsettled())
	}
}

func TestSearchRetryDoesNotApplyToWrites(t *testing.T) {
	var calls atomic.Int32
	_, srv := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) })
	c := New("test", monobank.WithBaseURL(srv.URL), monobank.WithRetry(3, time.Millisecond, time.Millisecond))
	ctx, track := notsent.Track(t.Context())
	_, err := c.SearchSalaryRegistryRecipients(ctx, &SearchSalaryRegistryRecipientRequest{RegistryReference: "ref", INN: testINN})
	require.Error(t, err)
	assert.EqualValues(t, 3, calls.Load())
	_, unsent := track.NotSent(err)
	assert.False(t, unsent)
	assert.False(t, track.Unsettled())
	err = c.SaveWebhook(ctx, &WebhookRequest{Login: "test", TokenSecret: "one", SigningSecret: "two", TokenURL: "https://example.org/token", HookURL: "https://example.org/hook"})
	require.Error(t, err)
	assert.EqualValues(t, 4, calls.Load())
	assert.True(t, track.Unsettled())
}

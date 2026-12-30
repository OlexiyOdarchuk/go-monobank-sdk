package corporate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestMonoID(t *testing.T) {
	const body = `{"clientId":"private-id","fName":"private-first","lName":"private-last","mName":"private-middle","birthDay":"31.12.1990","gender":"woman","inn":"0012345678","documentType":"idpassport","passportSeries":"","passportNumber":"000123456","addressOfBirth":"","addressOfRegistration":"private-address","phoneNumber":"private-phone","email":"private-email"}`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/personal/client-info", r.RequestURI)
		_, _ = w.Write([]byte(body))
	})
	out, err := c.MonoID(t.Context(), "request")
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, MonoIDCard, out.DocumentType)
	assert.Equal(t, MonoIDWoman, out.Gender)
	assert.Equal(t, "private-first", out.FirstName)
	assert.Equal(t, "private-last", out.LastName)
	b, err := json.Marshal(out)
	require.NoError(t, err)
	assert.JSONEq(t, body, string(b))
	for _, v := range []any{out, *out} {
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("identity", "data", v)
		fmt.Fprintf(&buf, "%v %+v %#v", v, v, v)
		assert.Contains(t, buf.String(), "***")
		for _, s := range []string{"private-", "31.12.1990", "woman", "0012345678", "000123456", "idpassport"} {
			assert.NotContains(t, buf.String(), s)
		}
	}
}

func TestMonoIDWithoutPayments(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"documentType":"future-doc","gender":"future-gender","fName":"test"}`))
	})
	out, err := c.MonoID(t.Context(), "request")
	require.NoError(t, err)
	assert.Empty(t, out.ClientID)
	assert.Equal(t, MonoIDDocumentType("future-doc"), out.DocumentType)
	assert.Equal(t, MonoIDGender("future-gender"), out.Gender)
}

func TestMonoIDMissingAddress(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errorDescription":"missing address"}`))
	})
	out, err := c.MonoID(t.Context(), "request")
	assert.Nil(t, out)
	var apiErr *monobank.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusInternalServerError, apiErr.StatusCode)
}

func TestMonoIDRequiresRequestID(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("missing request ID reached the bank") })
	for _, id := range []string{"", " \t\u00a0"} {
		out, err := c.MonoID(t.Context(), id)
		require.ErrorIs(t, err, ErrEmptyID)
		assert.Nil(t, out)
	}
}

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
	const body = `{"clientId":"private-id","fName":"private-first","lName":"private-last","mName":"private-middle","birthDay":"31.12.1990","gender":"woman","inn":"0012345678","documentType":"idpassport","passportSeries":"private-series","passportNumber":"000123456","addressOfBirth":"","addressOfRegistration":"private-address","phoneNumber":"private-phone","email":"private-email"}`
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/personal/client-info", r.RequestURI)
		_, _ = w.Write([]byte(body))
	})
	out, err := c.MonoID(t.Context(), "request")
	require.NoError(t, err)
	require.NotNil(t, out)
	// The addressOfBirth is empty here, as the spec says it always is; a
	// value in it is checked by TestMonoIDNoData.
	assert.Equal(t, MonoIDInfo{
		ClientID:              "private-id",
		FirstName:             "private-first",
		LastName:              "private-last",
		MiddleName:            "private-middle",
		BirthDay:              "31.12.1990",
		Gender:                MonoIDWoman,
		INN:                   "0012345678",
		DocumentType:          MonoIDCard,
		PassportNumber:        "000123456",
		PassportSeries:        "private-series",
		AddressOfRegistration: "private-address",
		PhoneNumber:           "private-phone",
		Email:                 "private-email",
	}, *out)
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

// The strings are the enums of documentType and gender in the spec.
func TestMonoIDConstants(t *testing.T) {
	for got, want := range map[MonoIDDocumentType]string{
		MonoIDPassport:        "passport",
		MonoIDForeignPassport: "zpassport",
		MonoIDCard:            "idpassport",
		MonoIDResidencePermit: "ident",
	} {
		assert.Equal(t, want, string(got))
	}
	for got, want := range map[MonoIDGender]string{
		MonoIDMan:   "man",
		MonoIDWoman: "woman",
	} {
		assert.Equal(t, want, string(got))
	}
}

func TestMonoIDNoData(t *testing.T) {
	read := func(t *testing.T, body string) (*MonoIDInfo, error) {
		t.Helper()
		c := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		return c.MonoID(t.Context(), "request")
	}
	for name, body := range map[string]string{
		"empty object":   `{}`,
		"clientId alone": `{"clientId":"private-id"}`,
		"ordinary grant": `{"clientId":"private-id","name":"private-name","isAdult":true,"permissions":"psf","webHookUrl":"","accounts":[{"id":"private-account"}],"jars":[]}`,
		"empty fields":   `{"clientId":"private-id","fName":"","lName":"","mName":"","birthDay":"","gender":"","inn":"","documentType":"","passportNumber":"","passportSeries":"","addressOfBirth":"","addressOfRegistration":"","phoneNumber":"","email":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			out, err := read(t, body)
			require.ErrorIs(t, err, ErrNoMonoIDData)
			assert.NotContains(t, err.Error(), "private-")
			assert.Nil(t, out)
		})
	}
	for field, want := range map[string]MonoIDInfo{
		"fName":                 {FirstName: "x"},
		"lName":                 {LastName: "x"},
		"mName":                 {MiddleName: "x"},
		"birthDay":              {BirthDay: "x"},
		"gender":                {Gender: "x"},
		"inn":                   {INN: "x"},
		"documentType":          {DocumentType: "x"},
		"passportNumber":        {PassportNumber: "x"},
		"passportSeries":        {PassportSeries: "x"},
		"addressOfBirth":        {AddressOfBirth: "x"},
		"addressOfRegistration": {AddressOfRegistration: "x"},
		"phoneNumber":           {PhoneNumber: "x"},
		"email":                 {Email: "x"},
	} {
		t.Run(field+" alone", func(t *testing.T) {
			out, err := read(t, `{"`+field+`":"x"}`)
			require.NoError(t, err)
			assert.Equal(t, want, *out)
		})
	}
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

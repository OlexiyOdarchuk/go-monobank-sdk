package corporate_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

const (
	tokenRequestID   = "secret-request-id"
	tokenRequestLink = "https://pay.example.org/secret-path?code=secret-code"
	tokenRequestHost = "https://pay.example.org/***"
)

func sampleTokenRequest() corporate.TokenRequest {
	return corporate.TokenRequest{RequestID: tokenRequestID, AcceptURL: tokenRequestLink}
}

// TokenRequest carries a request id and an approval link. Like the other
// corporate types, it prints a masked view under every verb: the id is
// hidden and the link keeps only its scheme and host.
func TestTokenRequestMasksIDAndLinkUnderEveryVerb(t *testing.T) {
	tr := sampleTokenRequest()
	for _, v := range []any{tr, &tr} {
		got := printedAll(v)
		for _, secret := range []string{tokenRequestID, "secret-path", "secret-code", tokenRequestLink} {
			assert.NotContains(t, got, secret, "%T", v)
		}
		assert.Contains(t, got, "requestId:***", "%T", v)
		assert.Contains(t, got, "acceptUrl:"+tokenRequestHost, "%T", v)
	}
	assert.Equal(t, "{requestId:*** acceptUrl:"+tokenRequestHost+"}", fmt.Sprintf("%v", &tr))
}

// A pointer verb prints an address, never the fields.
func TestTokenRequestPointerVerbShowsNoFields(t *testing.T) {
	tr := sampleTokenRequest()
	got := fmt.Sprintf("%p", &tr)
	assert.NotContains(t, got, tokenRequestID)
	assert.NotContains(t, got, "secret-path")
}

func TestTokenRequestSlogShowsMaskedView(t *testing.T) {
	tr := sampleTokenRequest()
	for _, v := range []any{tr, &tr} {
		var text, js bytes.Buffer
		slog.New(slog.NewTextHandler(&text, noTime)).Info("x", slog.Any("req", v))
		slog.New(slog.NewJSONHandler(&js, noTime)).Info("x", slog.Any("req", v))

		for _, out := range []string{text.String(), js.String()} {
			assert.NotContains(t, out, tokenRequestID, "%T", v)
			assert.NotContains(t, out, "secret-path", "%T", v)
			assert.NotContains(t, out, "secret-code", "%T", v)
		}
		assert.Contains(t, text.String(), "req.requestId=***", "%T", v)
		assert.Contains(t, text.String(), "req.acceptUrl="+tokenRequestHost, "%T", v)

		var rec struct {
			Req map[string]string `json:"req"`
		}
		require.NoError(t, json.Unmarshal(js.Bytes(), &rec), "%T", v)
		assert.Equal(t, map[string]string{"requestId": "***", "acceptUrl": tokenRequestHost}, rec.Req, "%T", v)
	}
}

// A field that is not set stays empty, so a missing value is not mistaken
// for a hidden one.
func TestTokenRequestEmptyFieldsStayEmpty(t *testing.T) {
	assert.Equal(t, "{requestId: acceptUrl:}", fmt.Sprintf("%+v", corporate.TokenRequest{}))
	assert.Equal(t, "{requestId:*** acceptUrl:}", fmt.Sprintf("%+v", corporate.TokenRequest{RequestID: tokenRequestID}))
}

func TestTokenRequestNilPointerDoesNotPanic(t *testing.T) {
	var tr *corporate.TokenRequest
	assert.NotPanics(t, func() {
		assert.Equal(t, "<nil>", fmt.Sprintf("%v", tr))
		_ = printedAll(tr)
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", slog.Any("req", tr))
		slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", slog.Any("req", tr))
	})
}

// The JSON is the wire format and is not masked.
func TestTokenRequestJSONKeepsRawValues(t *testing.T) {
	tr := sampleTokenRequest()
	want := `{"tokenRequestId":"` + tokenRequestID + `","acceptUrl":"` + tokenRequestLink + `"}`
	for _, v := range []any{tr, &tr} {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(b), "%T", v)
	}
	var back corporate.TokenRequest
	require.NoError(t, json.Unmarshal([]byte(want), &back))
	assert.Equal(t, tr, back)
}

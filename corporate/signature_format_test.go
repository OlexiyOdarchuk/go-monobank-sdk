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
	sigRequestID   = "secret-sig-request-id"
	sigDeeplink    = "https://pay.example.org/secret-path?code=secret-code"
	sigDeeplinkMsk = "https://pay.example.org/***"
)

func sampleSignatureCreateResponse() corporate.SignatureCreateResponse {
	return corporate.SignatureCreateResponse{RequestID: sigRequestID, Deeplink: sigDeeplink}
}

// SignatureCreateResponse carries a request id and a link that opens the
// signing flow. Like the other corporate types, it prints a masked view
// under every verb: the id is hidden and the link keeps only its scheme
// and host.
func TestSignatureCreateResponseMasksIDAndLinkUnderEveryVerb(t *testing.T) {
	r := sampleSignatureCreateResponse()
	for _, v := range []any{r, &r} {
		got := printedAll(v)
		for _, secret := range []string{sigRequestID, "secret-path", "secret-code", sigDeeplink} {
			assert.NotContains(t, got, secret, "%T", v)
		}
		assert.Contains(t, got, "requestId:***", "%T", v)
		assert.Contains(t, got, "deeplink:"+sigDeeplinkMsk, "%T", v)
	}

	want := "{requestId:*** deeplink:" + sigDeeplinkMsk + "}"
	for _, verb := range []string{"%v", "%+v", "%s"} {
		assert.Equal(t, want, fmt.Sprintf(verb, r), verb)
		assert.Equal(t, want, fmt.Sprintf(verb, &r), verb)
	}
}

func TestSignatureCreateResponseImplementsLogValuerAndFormatter(t *testing.T) {
	r := sampleSignatureCreateResponse()
	for _, v := range []any{r, &r} {
		_, isLogValuer := v.(slog.LogValuer)
		_, isFormatter := v.(fmt.Formatter)
		assert.True(t, isLogValuer, "%T is not a slog.LogValuer", v)
		assert.True(t, isFormatter, "%T is not a fmt.Formatter", v)
	}
}

// A struct that holds the response, by value or by pointer, prints the
// masked view of it too.
func TestSignatureCreateResponseMaskedAsFieldOfAnotherStruct(t *testing.T) {
	type outer struct {
		Title string
		ByVal corporate.SignatureCreateResponse
		ByPtr *corporate.SignatureCreateResponse
	}
	r := sampleSignatureCreateResponse()
	o := outer{Title: "t", ByVal: r, ByPtr: &r}
	for _, v := range []any{o, &o} {
		for _, verb := range []string{"%v", "%+v", "%s"} {
			got := fmt.Sprintf(verb, v)
			for _, secret := range []string{sigRequestID, "secret-path", "secret-code"} {
				assert.NotContains(t, got, secret, "%T %s", v, verb)
			}
			assert.Contains(t, got, "requestId:***", "%T %s", v, verb)
		}
	}
	assert.Equal(t,
		"{Title:t ByVal:{requestId:*** deeplink:"+sigDeeplinkMsk+"} ByPtr:{requestId:*** deeplink:"+sigDeeplinkMsk+"}}",
		fmt.Sprintf("%+v", o))
}

// A pointer verb prints an address, never the fields.
func TestSignatureCreateResponsePointerVerbShowsNoFields(t *testing.T) {
	r := sampleSignatureCreateResponse()
	got := fmt.Sprintf("%p", &r)
	assert.NotContains(t, got, sigRequestID)
	assert.NotContains(t, got, "secret-path")
}

func TestSignatureCreateResponseSlogShowsMaskedView(t *testing.T) {
	r := sampleSignatureCreateResponse()
	for _, v := range []any{r, &r} {
		var text, js bytes.Buffer
		slog.New(slog.NewTextHandler(&text, noTime)).Info("x", slog.Any("resp", v))
		slog.New(slog.NewJSONHandler(&js, noTime)).Info("x", slog.Any("resp", v))

		for _, out := range []string{text.String(), js.String()} {
			assert.NotContains(t, out, sigRequestID, "%T", v)
			assert.NotContains(t, out, "secret-path", "%T", v)
			assert.NotContains(t, out, "secret-code", "%T", v)
		}
		assert.Contains(t, text.String(), "resp.requestId=***", "%T", v)
		assert.Contains(t, text.String(), "resp.deeplink="+sigDeeplinkMsk, "%T", v)

		var rec struct {
			Resp map[string]string `json:"resp"`
		}
		require.NoError(t, json.Unmarshal(js.Bytes(), &rec), "%T", v)
		assert.Equal(t, map[string]string{"requestId": "***", "deeplink": sigDeeplinkMsk}, rec.Resp, "%T", v)
	}
}

// A field that is not set stays empty, so a missing value is not mistaken
// for a hidden one.
func TestSignatureCreateResponseEmptyFieldsStayEmpty(t *testing.T) {
	assert.Equal(t, "{requestId: deeplink:}", fmt.Sprintf("%+v", corporate.SignatureCreateResponse{}))
	assert.Equal(t, "{requestId:*** deeplink:}",
		fmt.Sprintf("%+v", corporate.SignatureCreateResponse{RequestID: sigRequestID}))
	assert.Equal(t, "{requestId: deeplink:"+sigDeeplinkMsk+"}",
		fmt.Sprintf("%+v", corporate.SignatureCreateResponse{Deeplink: sigDeeplink}))
}

func TestSignatureCreateResponseNilPointerDoesNotPanic(t *testing.T) {
	var r *corporate.SignatureCreateResponse
	assert.NotPanics(t, func() {
		assert.Equal(t, "<nil>", fmt.Sprintf("%v", r))
		_ = printedAll(r)
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", slog.Any("resp", r))
		slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", slog.Any("resp", r))
	})
}

// The JSON is the wire format and is not masked.
func TestSignatureCreateResponseJSONKeepsRawValues(t *testing.T) {
	r := sampleSignatureCreateResponse()
	want := `{"requestId":"` + sigRequestID + `","deeplink":"` + sigDeeplink + `"}`
	for _, v := range []any{r, &r} {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		assert.JSONEq(t, want, string(b), "%T", v)
	}
	var back corporate.SignatureCreateResponse
	require.NoError(t, json.Unmarshal([]byte(want), &back))
	assert.Equal(t, r, back)
}

// SignatureStatusResponse already masked the documents; its request id is
// hidden like the id in the create response.
func TestSignatureStatusResponseMasksRequestID(t *testing.T) {
	doc := corporate.Document{Name: "a.pdf", Hash: "AB", Status: corporate.DocPending}
	s := corporate.SignatureStatusResponse{RequestID: sigRequestID, Documents: []corporate.Document{doc}}
	for _, v := range []any{s, &s} {
		got := printedAll(v)
		assert.NotContains(t, got, sigRequestID, "%T", v)
		assert.Contains(t, got, "requestId:***", "%T", v)
		assert.Contains(t, got, "documents:", "%T", v)

		var text, js bytes.Buffer
		slog.New(slog.NewTextHandler(&text, noTime)).Info("x", slog.Any("resp", v))
		slog.New(slog.NewJSONHandler(&js, noTime)).Info("x", slog.Any("resp", v))
		assert.NotContains(t, text.String(), sigRequestID, "%T", v)
		assert.NotContains(t, js.String(), sigRequestID, "%T", v)
		assert.Contains(t, text.String(), "resp.requestId=***", "%T", v)

		var rec struct {
			Resp struct {
				RequestID string         `json:"requestId"`
				Documents map[string]any `json:"documents"`
			} `json:"resp"`
		}
		require.NoError(t, json.Unmarshal(js.Bytes(), &rec), "%T", v)
		assert.Equal(t, "***", rec.Resp.RequestID, "%T", v)
		assert.Len(t, rec.Resp.Documents, 1, "%T", v)
	}

	// Inside another struct, by value and by pointer.
	type outer struct {
		ByVal corporate.SignatureStatusResponse
		ByPtr *corporate.SignatureStatusResponse
	}
	got := fmt.Sprintf("%+v", outer{ByVal: s, ByPtr: &s})
	assert.NotContains(t, got, sigRequestID)
	assert.Contains(t, got, "requestId:***")
}

// An id that is not set stays empty and is not shown as hidden.
func TestSignatureStatusResponseEmptyRequestIDStaysEmpty(t *testing.T) {
	assert.Equal(t, "{requestId:}", fmt.Sprintf("%+v", corporate.SignatureStatusResponse{}))
}

// The JSON is the wire format and is not masked.
func TestSignatureStatusResponseJSONKeepsRawValues(t *testing.T) {
	s := corporate.SignatureStatusResponse{
		RequestID: sigRequestID,
		Documents: []corporate.Document{{Name: "a.pdf", Hash: "AB", Type: "pdf", Status: corporate.DocPending}},
	}
	want := `{"requestId":"` + sigRequestID + `","documents":[` +
		`{"name":"a.pdf","hash":"AB","type":"pdf","status":"pending"}]}`
	b, err := json.Marshal(s)
	require.NoError(t, err)
	assert.JSONEq(t, want, string(b))
	var back corporate.SignatureStatusResponse
	require.NoError(t, json.Unmarshal([]byte(want), &back))
	assert.Equal(t, s, back)
}

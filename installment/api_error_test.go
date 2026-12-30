package installment_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

func TestAPIError_keepsLongMessage(t *testing.T) {
	const limit = 1024
	body := func(message string) string { return `{"message":"` + message + `"}` }

	exact := strings.Repeat("y", limit)
	assert.Equal(t, exact, apiErrorFor(t, http.StatusBadRequest, body(exact)).Message)
	assert.Equal(t, exact+"y", apiErrorFor(t, http.StatusBadRequest, body(exact+"y")).Message)

	e := apiErrorFor(t, http.StatusBadGateway, body(strings.Repeat("y", 600_000)))
	assert.Equal(t, strings.Repeat("y", 600_000), e.Message)
	assert.Equal(t, "tr-9", e.TraceID)

	// A multibyte character crosses the former byte limit.
	e = apiErrorFor(t, http.StatusBadRequest, body("y"+strings.Repeat("ї", limit)))
	assert.True(t, utf8.ValidString(e.Message))
	assert.Equal(t, "y"+strings.Repeat("ї", limit), e.Message)
}

// A JSON error body can echo the request back. It must not reach
// Message through the path for gateway pages, whether it decodes or not.
func TestAPIError_jsonWithoutUsableMessage(t *testing.T) {
	pad := strings.Repeat("z", installment.MaxJSONResponseBytes)
	bodies := map[string]string{
		"message is a number":     `{"message":123,"phone":"` + fmtPhone + `"}`,
		"message is an object":    `{"message":{"phone":"` + fmtPhone + `"}}`,
		"message is an array":     `{"message":["` + fmtPhone + `"]}`,
		"array":                   `[{"phone":"` + fmtPhone + `"}]`,
		"string":                  `"` + fmtPhone + `"`,
		"cut short":               `{"error":"invalid","phone":"` + fmtPhone + `"`,
		"cut inside a string":     `{"phone":"` + fmtPhone,
		"cut array":               `[{"phone":"` + fmtPhone + `"},`,
		"cut top-level string":    `"` + fmtPhone,
		"followed by other text":  `{"phone":"` + fmtPhone + `"} upstream error`,
		"leading whitespace":      "\r\n  " + `{"phone":"` + fmtPhone + `"`,
		"byte order mark":         "\xef\xbb\xbf" + `{"phone":"` + fmtPhone + `"}`,
		"longer than is read":     `{"phone":"` + fmtPhone + `","pad":"` + pad + `"}`,
		"message after the limit": `{"phone":"` + fmtPhone + `","pad":"` + pad + `","message":"late"}`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			e := apiErrorFor(t, http.StatusBadRequest, body)
			assert.Empty(t, e.Message)
			assert.Equal(t, "installment: 400 (trace=tr-9)", e.Error())
		})
	}
}

func TestAPIError_textBodyKeepsSnippet(t *testing.T) {
	assert.Equal(t, "upstream request timeout", apiErrorFor(t, http.StatusGatewayTimeout, "upstream request timeout").Message)
	assert.Empty(t, apiErrorFor(t, http.StatusBadGateway, "").Message)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// endlessBody is a response body that never ends and counts how much
// of it was read.
type endlessBody struct{ read int }

func (b *endlessBody) Read(p []byte) (int, error) {
	const stop = 8 * installment.MaxJSONResponseBytes
	if b.read >= stop {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = 'x'
	}
	b.read += len(p)

	return len(p), nil
}

func (b *endlessBody) Close() error { return nil }

// An error answer is not a PDF, so it is read with the JSON limit and
// not with the 50 MiB one.
func TestGuaranteeLetterPDF_errorBodyReadIsBounded(t *testing.T) {
	body := &endlessBody{}
	cli, err := installment.New(testStoreID, testSecret, installment.WithRetry(1, 0, 0), installment.WithHTTPClient(&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}, Body: body}, nil
		}),
	}))
	require.NoError(t, err)

	_, err = cli.GuaranteeLetterPDF(context.Background(), &installment.OrderDataRequest{OrderID: "o"})
	var apiErr *installment.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.LessOrEqual(t, body.read, installment.MaxJSONResponseBytes)
}

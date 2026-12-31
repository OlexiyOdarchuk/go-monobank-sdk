package monobank_test

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// Client.Do skips one byte order mark before the JSON that it reads (RFC 8259,
// section 8.1), and gives bytes as they came.
func TestDo_byteOrderMark(t *testing.T) {
	const mark = "\ufeff"
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		do := func(t *testing.T, status int, body string, out any) error {
			t.Helper()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()
			req, err := http.NewRequestWithContext(t.Context(), method, "/x", http.NoBody)
			require.NoError(t, err)

			return monobank.New(monobank.WithBaseURL(srv.URL), monobank.WithRetry(1, 0, 0)).Do(req, out)
		}
		t.Run(method, func(t *testing.T) {
			var own struct{ A string }
			require.NoError(t, do(t, 200, mark+`{"a":"`+mark+`1"}`, &own))
			assert.Equal(t, mark+"1", own.A)
			for _, body := range []string{mark + mark + `{"a":"1"}`, `{` + mark + `"a":"1"}`, " " + mark + `{"a":"1"}`} {
				require.ErrorContains(t, do(t, 200, body, &own), "not JSON", "%q", body)
			}
			require.ErrorIs(t, do(t, 200, mark, &own), monobank.ErrEmptyResponse)

			var (
				raw    []byte
				writer bytes.Buffer
			)
			for _, body := range []string{mark + `{"a":"1"}`, mark, mark + "%PDF-1.7", mark + mark + "{}"} {
				require.NoError(t, do(t, 200, body, &raw))
				assert.Equal(t, body, string(raw))
				writer.Reset()
				require.NoError(t, do(t, 200, body, &writer))
				assert.Equal(t, body, writer.String())
				require.NoError(t, do(t, 200, body, nil))
			}

			// A refusal, with its body as it came.
			refusal := mark + `{"errCode":"X1","errText":"why"}`
			for status, outs := range map[int][]any{200: {&own, &raw, &writer, nil}, 400: {&own}} {
				for _, out := range outs {
					var api *monobank.APIError
					require.ErrorAs(t, do(t, status, refusal, out), &api, "%d %T", status, out)
					assert.Equal(t, refusal, string(api.Body), "%d %T", status, out)
					assert.Equal(t, "X1", api.ErrorCode)
					assert.Contains(t, api.Error(), "why")
				}
			}

			var api *monobank.APIError
			require.ErrorAs(t, do(t, 400, mark+`{"errorCode":{"a":1}}`, nil), &api)
			assert.Contains(t, api.Error(), "the answer has errorCode")
			require.ErrorAs(t, do(t, 400, refusal, nil), &api)
			acq, ok := acquiring.AsAPIError(api)
			require.True(t, ok)
			assert.Equal(t, acquiring.ErrCode("X1"), acq.Code)
			assert.Equal(t, "why", acq.Text)

			// An error of the API that is JSON does not come from the edge.
			require.ErrorAs(t, do(t, 403, mark+`{"errorDescription":"why"}`, nil), &api)
			assert.False(t, api.IsEdgeBlock())
			require.ErrorAs(t, do(t, 400, mark+refusal, nil), &api)
			assert.Empty(t, api.ErrorCode)
			assert.False(t, strings.Contains(api.Error(), "why"), api.Error())
		})
	}
}

// The signature of a webhook covers its bytes, so its body stays as it is, and
// a mark is no JSON.
func TestWebhook_byteOrderMark(t *testing.T) {
	const mark = "\ufeff"
	_, err := webhook.Parse([]byte(mark + `{"type":"StatementItem","data":{"account":"a","statementItem":{"id":"1","time":1}}}`))
	require.Error(t, err)
	_, err = acquiring.ParseWebhook([]byte(mark + `{"invoiceId":"a","status":"created","modifiedDate":"2026-01-01T00:00:00Z"}`))
	require.Error(t, err)
	_, err = installment.ParseCallback([]byte(mark + `{"order_id":"a","state":"SUCCESS"}`))
	require.Error(t, err)
}

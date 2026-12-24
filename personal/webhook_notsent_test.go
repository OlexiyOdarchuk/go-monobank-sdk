package personal

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

func TestSetWebHook_refusalSaysNothingWasSent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	c := New("token", monobank.WithBaseURL(srv.URL))
	const good = "https://hook.example/s3cret"
	for name, tc := range map[string]struct {
		uri    string
		filter json.RawMessage
		want   error
	}{
		"http":           {uri: "http://hook.example/s3cret", want: ErrInsecureWebHook},
		"no host":        {uri: "https:///s3cret", want: ErrInvalidWebHook},
		"empty":          {uri: " ", want: ErrInvalidWebHook},
		"empty filter":   {uri: good, filter: json.RawMessage(" "), want: ErrInvalidWebHook},
		"invalid filter": {uri: good, filter: json.RawMessage(`{"s3cret`), want: ErrInvalidWebHook},
	} {
		t.Run(name, func(t *testing.T) {
			var err error
			if tc.filter == nil {
				err = c.SetWebHook(t.Context(), tc.uri)
			} else {
				err = c.SetWebHookWithFilter(t.Context(), tc.uri, tc.filter)
			}
			require.ErrorIs(t, err, tc.want)
			why, ok := notsent.Reason(err)
			require.True(t, ok)
			assert.Equal(t, err.Error(), why)
			assert.NotContains(t, why, "s3cret")
		})
	}
	_, ok := notsent.Reason(c.SetWebHook(t.Context(), good))
	assert.False(t, ok, "the bank answered")
}

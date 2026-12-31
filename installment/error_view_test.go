package installment_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// Every verb and slog print the text of Error, and JSON has the same data.
func TestAPIError_views(t *testing.T) {
	e := &installment.APIError{
		StatusCode: 400, Message: "bad\nname", TraceID: "t-1", RetryAfter: 2 * time.Second, Route: "/api/order/state",
	}
	const want = "installment: 400: bad\\nname (trace=t-1)"
	require.Equal(t, want, e.Error())

	for _, v := range []any{e, *e} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%d", "%s", "%q", "%x"} {
			assert.Equal(t, want, fmt.Sprintf(verb, v), "%T %s", v, verb)
		}
		var text, js strings.Builder
		slog.New(slog.NewTextHandler(&text, nil)).Info("m", "err", v)
		slog.New(slog.NewJSONHandler(&js, nil)).Info("m", "err", v)
		assert.Contains(t, text.String(), "err="+fmt.Sprintf("%q", want))
		var line struct{ Err string }
		require.NoError(t, json.Unmarshal([]byte(js.String()), &line))
		assert.Equal(t, want, line.Err)

		b, err := json.Marshal(map[string]any{"err": v})
		require.NoError(t, err)
		assert.JSONEq(t, `{"err":{"StatusCode":400,"message":"bad\nname","TraceID":"t-1","RetryAfter":2000000000,"Route":"/api/order/state"}}`, string(b))
	}
}

// Around another error it prints alike, and errors.As finds the fields.
func TestAPIError_insideAnotherError(t *testing.T) {
	e := &installment.APIError{
		StatusCode: 400, Message: "bad\nname", TraceID: "t-1", RetryAfter: 2 * time.Second, Route: "/api/order/state",
	}
	for name, err := range map[string]error{
		"wrapped": fmt.Errorf("pay: %w", e), "joined": errors.Join(io.EOF, e), "both": fmt.Errorf("pay: %w", errors.Join(e, io.EOF)),
	} {
		var log strings.Builder
		slog.New(slog.NewJSONHandler(&log, nil)).Info("m", "err", err)
		b, jsonErr := json.Marshal(struct{ Err error }{err})
		require.NoError(t, jsonErr)
		out := []string{log.String(), string(b)}
		for _, verb := range []string{"%v", "%+v", "%#v", "%d"} {
			out = append(out, fmt.Sprintf(verb, err))
		}
		assert.Contains(t, out[2], e.Error(), name)
		for _, s := range out {
			assert.NotContains(t, s, "s3cret", name)
			assert.NotContains(t, s, "bad\nname", name)
		}
		var got *installment.APIError
		require.ErrorAs(t, err, &got, name)
		assert.Same(t, e, got)
		assert.Equal(t, 400, got.StatusCode)
		assert.Equal(t, "/api/order/state", got.Route)
	}
}

// JSON cuts the text of the bank as Error does, at 512 characters.
func TestAPIError_longTextInJSON(t *testing.T) {
	for n, want := range map[int]string{512: strings.Repeat("ї", 512), 513: strings.Repeat("ї", 512) + "…"} {
		b, err := json.Marshal(&installment.APIError{StatusCode: 400, Message: strings.Repeat("ї", n), TraceID: strings.Repeat("ї", n)})
		require.NoError(t, err)
		var got map[string]any
		require.NoError(t, json.Unmarshal(b, &got))
		for _, key := range []string{"message", "TraceID"} {
			assert.Equal(t, want, got[key], key)
		}
	}
}

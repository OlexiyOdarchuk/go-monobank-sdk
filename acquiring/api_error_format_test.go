package acquiring_test

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// APIError holds the root client's error, whose body and URL are not for a log.
// Every way to print it gives the text of Error, as a value and as a pointer.
func TestAPIError_everyWayToPrintIt(t *testing.T) {
	base := &monobank.APIError{
		StatusCode: http.StatusBadRequest, Method: http.MethodGet,
		URL:  "/api/merchant/invoice/status?invoiceId=s3cret-id",
		Body: []byte(`{"errCode":"1001","errText":"no way","x":"s3cret-body"}`),
	}
	e, ok := acquiring.AsAPIError(base)
	require.True(t, ok)
	want := "acquiring: HTTP 400 1001: no way"
	require.Equal(t, want, e.Error())

	for _, v := range []any{e, *e} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x"} {
			assert.Equal(t, want, fmt.Sprintf(verb, v), "%T %s", v, verb)
		}
		value, ok := v.(slog.LogValuer)
		require.True(t, ok, "%T", v)
		assert.Equal(t, want, value.LogValue().String())

		var text bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).Info("x", "err", v)
		assert.Contains(t, text.String(), want)
		assert.NotContains(t, text.String(), "s3cret")
	}

	// It is still the same error.
	wrapped := fmt.Errorf("refund: %w", e)
	assert.Equal(t, "refund: "+want, wrapped.Error())
	var root *monobank.APIError
	require.ErrorAs(t, wrapped, &root)
	assert.Same(t, base, root)
	assert.True(t, errors.Is(wrapped, e))
}

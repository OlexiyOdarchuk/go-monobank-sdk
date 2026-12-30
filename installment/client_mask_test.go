package installment_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/installment"
)

// A client prints the same masked view as a value and as a pointer, alone
// and nested.
func TestClientMaskByValueAndPointer(t *testing.T) {
	cli, err := installment.New("store-1", "MARKsecret",
		installment.WithBaseURL("https://MARKuser:MARKpass@proxy.example:8443/MARKpath"))
	require.NoError(t, err)
	const want = "{storeID:store-1 secret:*** baseURL:https://proxy.example:8443/***}"

	for _, v := range []any{cli, *cli} {
		for _, verb := range fmtVerbs {
			assert.Equal(t, want, fmt.Sprintf(verb, v), "%T %s", v, verb)
		}
		assert.Equal(t, want, v.(fmt.Stringer).String(), "%T", v)
		assert.Equal(t, want, v.(fmt.GoStringer).GoString(), "%T", v)

		var text, js bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).Info("x", "v", v)
		slog.New(slog.NewJSONHandler(&js, nil)).Info("x", "v", v)
		assert.Contains(t, text.String(), "v.storeID=store-1 v.secret=*** v.baseURL=https://proxy.example:8443/***", "%T", v)
		assert.Contains(t, js.String(), `"v":{"storeID":"store-1","secret":"***","baseURL":"https://proxy.example:8443/***"}`, "%T", v)
	}
	for _, v := range []any{
		struct{ V any }{*cli}, struct{ V installment.Client }{*cli}, &struct{ V installment.Client }{*cli},
		[]installment.Client{*cli}, map[string]installment.Client{"k": *cli},
		struct{ V *installment.Client }{cli}, []*installment.Client{cli}, map[string]*installment.Client{"k": cli},
	} {
		for _, verb := range fmtVerbs {
			out := fmt.Sprintf(verb, v)
			assert.Contains(t, out, want, "%T %s", v, verb)
			assert.NotContains(t, out, "MARK", "%T %s", v, verb)
		}
		var logs bytes.Buffer
		slog.New(slog.NewTextHandler(&logs, nil)).Info("x", "v", v)
		slog.New(slog.NewJSONHandler(&logs, nil)).Info("x", "v", v)
		assert.NotContains(t, logs.String(), "MARK", "%T", v)
	}
}

func TestNilClientPrints(t *testing.T) {
	var cli *installment.Client
	for _, verb := range fmtVerbs {
		assert.Equal(t, "<nil>", fmt.Sprintf(verb, cli), verb)
		assert.Contains(t, fmt.Sprintf(verb, struct{ V *installment.Client }{cli}), "<nil>}", verb)
	}
	assert.NotPanics(t, func() { printedAll(cli) })
}

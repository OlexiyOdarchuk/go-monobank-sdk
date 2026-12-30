package monobank_test

import (
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/masktest"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/jar"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/personal"
	"github.com/stretchr/testify/require"
)

func TestClientMasks(t *testing.T) {
	const base = "https://MARKuser:MARKpass@proxy.example:8443/MARKpath?q=MARKquery#MARKfrag"
	const token = "MARKtoken"
	const masked = "https://proxy.example:8443/***"
	const shared = "{type:monobank.Client baseURL:" + masked + "}"
	opts := []monobank.Option{monobank.WithBaseURL(base), monobank.WithUserAgent("MARKagent")}
	corp, err := corporate.New(&auth.CorpAuthMaker{}, opts...)
	require.NoError(t, err)
	j, err := jar.New(jar.WithAPIBaseURL(base), jar.WithSendBaseURL("https://MARKsend@send.example/MARKpath"), jar.WithUserAgentPrefix("MARKprefix"))
	require.NoError(t, err)
	masktest.RunClients(t, []masktest.Case{
		{V: *j, Want: "{type:jar.Client apiBase:" + masked + " sendBase:https://send.example/***}"},
		{V: monobank.New(opts...), Want: shared},
		{V: *personal.New(token, opts...), Want: "{type:personal.Client http:" + shared + "}"},
		{V: *corp, Want: "{type:corporate.Client http:" + shared + "}"},
		{V: *bank.New(opts...), Want: "{type:bank.Client http:" + shared + "}"},
		{V: *business.New(token, opts...), Want: "{type:business.Client http:" + shared + "}"},
		{V: *acquiring.New(token, opts...), Want: "{type:acquiring.Client mode:production http:" + shared + "}"},
		{V: acquiring.Client{}, Want: "{type:acquiring.Client mode:production http:{type:monobank.Client baseURL:}}"},
		{V: *openbanking.New(opts...), Want: "{type:openbanking.Client http:" + shared + "}"},
	})
}

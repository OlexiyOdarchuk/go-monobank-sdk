package openbanking_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

// Each part of the address that has to stay out of a log has a marker
// of its own, so that a failure names the part.
func TestInitiationOptionsShowOnlyRedirectOrigin(t *testing.T) {
	markers := []string{"MARKuser", "MARKpass", "MARKpath", "MARKquery", "MARKfragment"}
	for _, tc := range []struct {
		name, uri, want string
	}{
		{
			"every part",
			"https://MARKuser:MARKpass@shop.example:8443/MARKpath?state=MARKquery#MARKfragment",
			"https://shop.example:8443/***",
		},
		{"path", "https://shop.example/MARKpath", "https://shop.example/***"},
		{"query", "https://shop.example?state=MARKquery", "https://shop.example/***"},
		{"fragment", "https://shop.example#MARKfragment", "https://shop.example/***"},
		{"user info", "https://MARKuser:MARKpass@shop.example", "https://shop.example"},
		{"user name", "https://MARKuser@shop.example/", "https://shop.example"},
		{"IPv6 host", "http://[::1]:8080/MARKpath", "http://[::1]:8080/***"},
		{"origin only", "https://shop.example", "https://shop.example"},
		// Of an app's own scheme only the scheme is shown.
		{"scheme of an app", "myapp://MARKuser/MARKpath?state=MARKquery", "myapp://***"},
		{"scheme of an app, no host", "com.example.app:/MARKpath?state=MARKquery", "com.example.app://***"},
		{"scheme of an app, opaque", "myapp:MARKpath", "myapp://***"},
		{"no host", "https:///MARKpath", "***"},
		{"no scheme", "MARKpath?state=MARKquery", "***"},
		{"bad port", "https://MARKuser:MARKpass@shop.example:port/MARKpath", "***"},
		{"bad escape", "https://shop.example/MARKpath%zz?state=MARKquery", "***"},
		{"control character", "https://shop.example/MARKpath\n", "***"},
		{"not set", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := openbanking.InitiationOptions{TPPRedirectURI: tc.uri}
			for _, v := range []any{o, &o} {
				var buf bytes.Buffer
				slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", "v", v)
				var rec struct {
					V struct {
						TPPRedirectURI *string `json:"tppRedirectURI"`
					} `json:"v"`
				}
				require.NoError(t, json.Unmarshal(buf.Bytes(), &rec))
				require.NotNil(t, rec.V.TPPRedirectURI, buf.String())
				assert.Equal(t, tc.want, *rec.V.TPPRedirectURI)

				buf.Reset()
				slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "v", v)
				assert.Contains(t, []string{
					"v.tppRedirectURI=" + tc.want + "\n", "v.tppRedirectURI=\"" + tc.want + "\"\n",
				}, buf.String()[bytes.Index(buf.Bytes(), []byte("v.tppRedirectURI=")):])

				for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
					assert.Contains(t, fmt.Sprintf(verb, v), "tppRedirectURI:"+tc.want+"}", verb)
				}
				for _, h := range []any{v, []any{v}, []openbanking.InitiationOptions{o}} {
					for _, m := range markers {
						assert.NotContains(t, printedValue(h), m)
					}
				}
			}
		})
	}
}

// printedValue prints v by itself and as the field of a struct. The JSON
// handler is left out: it encodes a value nested in another type by the
// JSON of that type, which is not masked.
func printedValue(v any) string {
	var buf bytes.Buffer
	for _, h := range []any{v, struct{ V any }{v}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			fmt.Fprintf(&buf, verb+"\n", h)
		}
		slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "v", h)
	}

	return buf.String()
}

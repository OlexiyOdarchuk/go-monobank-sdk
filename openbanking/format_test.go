package openbanking_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/openbanking"
)

func printedAll(v any) string {
	var out []string
	for _, h := range []any{v, struct{ V any }{v}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			out = append(out, fmt.Sprintf(verb, h))
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", "v", v)
	slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "v", v)

	return strings.Join(append(out, buf.String()), "\n")
}

func TestMTLSConfigFormatMasksKey(t *testing.T) {
	key := []byte("-----BEGIN EC PRIVATE KEY-----\nMHcCAQEEIKeyMaterialForTest\n-----END EC PRIVATE KEY-----\n")
	cert := []byte("-----BEGIN CERTIFICATE-----\nMIIBcertificate\n-----END CERTIFICATE-----\n")
	cfg := openbanking.MTLSConfig{CertPEM: cert, KeyPEM: key}
	hidden := []string{
		"KeyMaterialForTest", base64.StdEncoding.EncodeToString(key),
		fmt.Sprint(key[:8]), fmt.Sprintf("%x", key[:8]),
	}
	for _, v := range []any{cfg, &cfg} {
		out := printedAll(v)
		for _, s := range hidden {
			if strings.Contains(out, s) {
				t.Errorf("%T output contains %q:\n%s", v, s, out)
			}
		}
	}
	assert.Equal(t, cfg.String(), cfg.GoString())
	assert.NotContains(t, cfg.String(), "KeyMaterialForTest")

	b, err := json.Marshal(cfg)
	require.NoError(t, err)
	assert.NotContains(t, string(b), base64.StdEncoding.EncodeToString(key))
	assert.NotContains(t, string(b), "KeyPEM")
	// The certificate is public and keeps its usual encoding.
	assert.Contains(t, string(b), `"CertPEM":"`+base64.StdEncoding.EncodeToString(cert)+`"`)
	// Decoding a configuration with a key still works.
	var back openbanking.MTLSConfig
	require.NoError(t, json.Unmarshal([]byte(`{"KeyPEM":"`+base64.StdEncoding.EncodeToString(key)+`"}`), &back))
	assert.Equal(t, key, back.KeyPEM)

	txt, err := cfg.MarshalText()
	require.NoError(t, err)
	assert.Equal(t, cfg.String(), string(txt))
}

func TestFormatMasksPersonalData(t *testing.T) {
	const (
		iban = "UA213223130000026007233566001"
		tin  = "3123456789"
		ip   = "198.51.100.23"
		name = "Олена Коваленко"
	)
	for _, v := range []any{
		openbanking.PSU{ID: tin, CorporateID: "12345678", IPAddress: ip},
		openbanking.Creditor{Name: name, CreditorID: tin},
		openbanking.AccountDetails{ResourceID: "r1", IBAN: iban},
		openbanking.AccountReference{IBAN: iban},
		openbanking.Party{Name: name},
		openbanking.InitiationOptions{PSU: openbanking.PSU{ID: tin, IPAddress: ip}},
		openbanking.AccountsOptions{AccountOptions: openbanking.AccountOptions{ConsentID: "c1", PSUIPAddress: ip}},
	} {
		out := printedAll(v)
		for _, s := range []string{iban, tin, ip, "Коваленко", "12345678"} {
			if strings.Contains(out, s) {
				t.Errorf("%T output contains %q:\n%s", v, s, out)
			}
		}
	}
}

// Embedding AccountOptions must not hide the outer type's own fields.
func TestOptionsFormatShowsOwnFields(t *testing.T) {
	o := openbanking.AccountsOptions{AccountOptions: openbanking.AccountOptions{ConsentID: "c1"}, WithBalance: true}
	assert.Contains(t, fmt.Sprint(o), "withBalance:true")
}

// noTime drops the timestamp, whose digits could match a short value
// the test looks for.
var noTime = &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}}

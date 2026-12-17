package corporate_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
)

func TestSignerLogValueMasksCompanyLikeName(t *testing.T) {
	s := fmtSignerValue()
	s.Company = "ТОВ Приклад"

	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", s)
	var rec struct {
		V struct {
			Company string `json:"company"`
		} `json:"v"`
	}
	require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), buf.String())
	assert.Equal(t, "Т"+strings.Repeat("*", 10), rec.V.Company)

	assert.NotContains(t, printedAll(s), "Приклад")
}

// A list used to be a []slog.Value, which the JSON handler wrote as
// [{}]: nothing leaked, but nothing was logged either.
func TestLists_LogValueUnderEveryHandler(t *testing.T) {
	second := fmtSignerValue()
	second.Date = "2026-12-02T10:00:00Z"
	signers := []corporate.Signer{fmtSignerValue(), second}
	docs := []corporate.Document{
		{Name: "Договір Шевченко.pdf", Hash: "hash-0", Link: "https://files.example.com/d/secret-path", Signers: signers},
		{Name: "Акт Шевченко.pdf", Hash: "hash-1", Link: "https://files.example.com/d/secret-path", Signers: signers},
	}

	for _, tc := range []struct {
		name string
		v    slog.LogValuer
		// prefix is the text handler's key of the list of signers in
		// the last document, path the same place in the JSON record.
		prefix string
		path   []string
	}{
		{"Document", docs[1], "v.signers", []string{"signers"}},
		{
			"SignatureStatusResponse",
			corporate.SignatureStatusResponse{RequestID: "rq-1", Documents: docs},
			"v.documents.1.signers", []string{"documents", "1", "signers"},
		},
		{
			"SignatureCreateRequest",
			corporate.SignatureCreateRequest{Documents: docs},
			"v.documents.1.signers", []string{"documents", "1", "signers"},
		},
	} {
		check := func(t *testing.T, out string) {
			t.Helper()
			for _, s := range []string{"Шевченко", "Приклад", fmtTIN, fmtEDRPOU, fmtSignature, fmtCert, "Директор", "secret-path"} {
				assert.NotContains(t, out, s)
			}
		}
		t.Run(tc.name+"/json", func(t *testing.T) {
			var buf bytes.Buffer
			slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "v", tc.v)
			check(t, buf.String())

			var rec struct {
				V map[string]any `json:"v"`
			}
			require.NoError(t, json.Unmarshal(buf.Bytes(), &rec), buf.String())
			var got any = rec.V
			for _, k := range tc.path {
				m, ok := got.(map[string]any)
				require.True(t, ok, "no object around %q: %s", k, buf.String())
				got = m[k]
			}
			list, ok := got.(map[string]any)
			require.True(t, ok, "signers are not an object: %s", buf.String())
			require.Len(t, list, 2)

			// Each element is logged as it is on its own, masking included.
			for i, key := range []string{"0", "1"} {
				var alone bytes.Buffer
				slog.New(slog.NewJSONHandler(&alone, nil)).Info("x", "v", signers[i])
				var want struct {
					V map[string]any `json:"v"`
				}
				require.NoError(t, json.Unmarshal(alone.Bytes(), &want))
				require.NotEmpty(t, want.V)
				assert.Equal(t, any(want.V), list[key])
			}
		})
		t.Run(tc.name+"/text", func(t *testing.T) {
			var buf bytes.Buffer
			slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "v", tc.v)
			out := buf.String()
			check(t, out)
			assert.Contains(t, out, tc.prefix+".0.date=2026-12-01T10:00:00Z ")
			assert.Contains(t, out, tc.prefix+".1.date=2026-12-02T10:00:00Z ")
			assert.Contains(t, out, tc.prefix+".0.signatureLen=26 ")
		})
	}
}

package corporate_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/corporate"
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

const (
	fmtSigner    = "Тарас Шевченко"
	fmtTIN       = "3123456789"
	fmtEDRPOU    = "40087654"
	fmtSignature = "MIIGsignatureBase64Value=="
	fmtCert      = "0000000000000000000000000000000000000001"
	fmtPhone     = "+380671234567"
	fmtEmail     = "taras@example.com"
)

func fmtSignerValue() corporate.Signer {
	return corporate.Signer{
		Name: fmtSigner, TIN: fmtTIN, CertSerial: fmtCert, Signature: fmtSignature,
		Date: "2026-12-01T10:00:00Z", EDRPOU: fmtEDRPOU, Company: "ТОВ Приклад", Post: "Директор",
	}
}

func TestProviderInfoMasksContactsAndRequests(t *testing.T) {
	p := corporate.ProviderInfo{
		ContactPerson: fmtSigner, Email: fmtEmail, Phone: fmtPhone, Description: "private-text",
		RenameRequest:     &corporate.RenameRequestView{Name: "private-new", OldName: "private-old", Cause: "private-comment"},
		PermissionRequest: &corporate.PermissionRequestView{Cause: "private-comment"},
	}
	for _, v := range []any{p, p.RenameRequest, p.PermissionRequest} {
		got := printedAll(v)
		for _, secret := range []string{fmtSigner, fmtEmail, fmtPhone, "private-"} {
			assert.NotContains(t, got, secret)
		}
	}
}

func TestFormatMasksSignersAndApplicants(t *testing.T) {
	signer := fmtSignerValue()
	doc := corporate.Document{
		Name: "Договір Шевченко.pdf", Hash: "abcdef", Link: "https://files.example.com/d/secret-path",
		Status: "signed", Signers: []corporate.Signer{signer},
	}
	logo := bytes.Repeat([]byte{0x89, 'P', 'N', 'G'}, 64)
	reg := corporate.RegistrationRequest{
		Pubkey: []byte("-----BEGIN PUBLIC KEY-----"), Name: "ТОВ Приклад", Description: "Сервіс",
		ContactPerson: fmtSigner, Phone: fmtPhone, Email: fmtEmail, Logo: logo,
	}
	for _, v := range []any{
		signer, doc, &doc,
		corporate.SignatureStatusResponse{RequestID: "rq-1", Documents: []corporate.Document{doc}},
		corporate.SignatureCreateRequest{
			Documents: []corporate.Document{doc}, CallbackURL: "https://shop.example.com/cb/secret-path",
			RedirectURL: "https://shop.example.com/done/secret-path",
		},
		reg, &reg,
	} {
		out := printedAll(v)
		for _, s := range []string{
			"Шевченко", fmtTIN, fmtEDRPOU, fmtSignature, fmtCert, fmtPhone, fmtEmail, "taras", "secret-path",
			fmt.Sprint(logo[:8]), "iVBO",
		} {
			if strings.Contains(out, s) {
				t.Errorf("%T output contains %q:\n%s", v, s, out)
			}
		}
	}
	assert.Contains(t, fmt.Sprint(reg), "logoBytes:256")
}

// These are request and response bodies; their JSON must not change.
func TestFormatLeavesJSONAlone(t *testing.T) {
	b, err := json.Marshal(fmtSignerValue())
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"Тарас Шевченко","tin":"3123456789","certSerial":"`+fmtCert+`",`+
		`"signature":"`+fmtSignature+`","date":"2026-12-01T10:00:00Z","edrpou":"40087654",`+
		`"company":"ТОВ Приклад","post":"Директор"}`, string(b))
	b, err = json.Marshal(corporate.RegistrationRequest{Phone: fmtPhone, Logo: []byte{1}})
	require.NoError(t, err)
	assert.JSONEq(t, `{"pubkey":null,"name":"","description":"","contactPerson":"","phone":"+380671234567",`+
		`"email":"","logo":"AQ=="}`, string(b))
}

// noTime drops the timestamp, whose digits could match a short value
// the test looks for.
var noTime = &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}}

func TestGrantRevokeResponseMasksRequestID(t *testing.T) {
	out := corporate.GrantRevokeResponse{RequestID: "secret-grant"}
	assert.NotContains(t, printedAll(out), out.RequestID)
	body, err := json.Marshal(out)
	require.NoError(t, err)
	assert.JSONEq(t, `{"requestId":"secret-grant","expiresAt":""}`, string(body))
}

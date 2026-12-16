package business_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/business"
)

const fmtToken = "bTestBusinessToken0123456789"

func printedAll(v any) string {
	var out []string
	for _, h := range []any{v, struct{ V any }{v}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d", "%x"} {
			out = append(out, fmt.Sprintf(verb, h))
		}
	}

	return strings.Join(out, "\n")
}

func TestTokenAuthFormatMasksToken(t *testing.T) {
	a := business.TokenAuth{Token: fmtToken}
	for _, v := range []any{a, &a} {
		if out := printedAll(v); strings.Contains(out, fmtToken) {
			t.Errorf("%T printed the token:\n%s", v, out)
		}
	}
	const want = "business.TokenAuth{Token:***}"
	if a.String() != want || a.GoString() != want || fmt.Sprint(a) != want {
		t.Errorf("String/GoString/Sprint = %q / %q / %q", a.String(), a.GoString(), fmt.Sprint(a))
	}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"Token":"***"}` {
		t.Errorf("json = %s", b)
	}
	txt, err := a.MarshalText()
	if err != nil || strings.Contains(string(txt), fmtToken) {
		t.Errorf("text = %s, %v", txt, err)
	}
	// An empty token stays visibly empty, so a missing setting can be
	// told apart from a set one.
	if b, _ := json.Marshal(business.TokenAuth{}); string(b) != `{"Token":""}` {
		t.Errorf("empty json = %s", b)
	}
}

func TestClientFormatMasksToken(t *testing.T) {
	cli := business.New(fmtToken)
	for _, v := range []any{cli, *cli} {
		if out := printedAll(v); strings.Contains(out, fmtToken) {
			t.Errorf("%T printed the token:\n%s", v, out)
		}
	}
}

func TestSalaryRegistryStatusMasksDeclineReason(t *testing.T) {
	const reason = "Отримувач Іваненко Петро: рахунок закрито"
	st := business.SalaryRegistryStatus{
		Status: business.RegistryFailed, UpdatedAt: "2026-12-01T10:00:00Z", DeclineReason: reason,
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, noTime)).Info("x", "st", st, "ptr", &st)
	slog.New(slog.NewTextHandler(&buf, noTime)).Info("x", "st", st)
	logged := buf.String()
	if strings.Contains(logged, "Іваненко") {
		t.Errorf("log contains the reason: %s", logged)
	}
	if !strings.Contains(logged, string(business.RegistryFailed)) || !strings.Contains(logged, "declineReasonSet") {
		t.Errorf("log lost the status: %s", logged)
	}
	if out := printedAll(st); strings.Contains(out, "Іваненко") {
		t.Errorf("fmt printed the reason:\n%s", out)
	}
}

func TestFormatMasksContact(t *testing.T) {
	c := business.Contact{ID: "c1", FullName: "Петро Іваненко", INN: "3123456789", IBAN: "UA213223130000026007233566001"}
	if out := printedAll(c); strings.Contains(out, "Іваненко") || strings.Contains(out, "3123456789") ||
		strings.Contains(out, "UA213223130000026007233566001") {
		t.Errorf("fmt printed personal data:\n%s", out)
	}
}

// noTime drops the timestamp, whose digits could match a short value
// the test looks for.
var noTime = &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 && a.Key == slog.TimeKey {
		return slog.Attr{}
	}

	return a
}}

func TestFormatMasksReceiptID(t *testing.T) {
	const receiptID = "receiptIdValue7Qx"
	item := business.StatementItem{ID: "op-1", ReceiptID: receiptID}
	if out := printedAll(item); strings.Contains(out, receiptID) {
		t.Errorf("output contains the receipt id:\n%s", out)
	}
}

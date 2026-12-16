package webhook_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

func TestResponseMasksAccountAndTransaction(t *testing.T) {
	const (
		account = "acc-8f3kQz1"
		text    = "Переказ для Олени Коваленко"
		iban    = "UA213223130000026007233566001"
	)
	ev := webhook.Response{Type: webhook.TypeStatementItem, Data: webhook.Data{
		AccountID:   account,
		Transaction: bank.Transaction{ID: "tx-1", Description: text, Comment: text, IBAN: iban},
	}}
	var out []string
	for _, v := range []any{ev, &ev, ev.Data} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			out = append(out, fmt.Sprintf(verb, v))
		}
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, noTime)).Info("event", "ev", v)
		slog.New(slog.NewTextHandler(&buf, noTime)).Info("event", "ev", v)
		out = append(out, buf.String())
	}
	all := strings.Join(out, "\n")
	for _, s := range []string{account, "Коваленко", iban} {
		if strings.Contains(all, s) {
			t.Errorf("output contains %q:\n%s", s, all)
		}
	}
	if !strings.Contains(all, "tx-1") || !strings.Contains(all, webhook.TypeStatementItem) {
		t.Errorf("output lost the event type or transaction id:\n%s", all)
	}
	// The payload keeps its JSON.
	b, err := json.Marshal(ev)
	if err != nil || !strings.Contains(string(b), account) {
		t.Errorf("json = %s, %v", b, err)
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

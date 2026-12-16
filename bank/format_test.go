package bank_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

const (
	fmtName   = "Олександра Сідоренко"
	fmtIBAN   = "UA213223130000026007233566001"
	fmtMask   = "537541******1234"
	fmtTIN    = "3123456789"
	fmtText   = "Оплата за лікування Іванові"
	fmtHook   = "https://example.com/hook/tenant-secret"
	fmtSendID = "send-id-123"
)

// assertPrintedWithout checks every common fmt verb on v and on a
// struct holding v in an exported field.
func assertPrintedWithout(t *testing.T, v any, hidden ...string) {
	t.Helper()
	for _, h := range []any{v, struct{ V any }{v}} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
			out := fmt.Sprintf(verb, h)
			for _, s := range hidden {
				if strings.Contains(out, s) {
					t.Errorf("%T %s contains %q: %s", h, verb, s, out)
				}
			}
		}
	}
}

func TestFormatMasksPersonalData(t *testing.T) {
	acc := bank.Account{AccountID: "acc-1", IBAN: fmtIBAN, CardMasks: []string{fmtMask}, SendID: fmtSendID}
	mc := bank.ManagedClient{ID: "mc-1", Name: fmtName, TIN: fmtTIN, Accounts: bank.Accounts{acc}}
	jar := bank.Jar{ID: "jar-1", Title: fmtText, Description: fmtText, SendID: fmtSendID}
	tx := bank.Transaction{
		ID: "tx-1", Description: fmtText, Comment: fmtText,
		IBAN: fmtIBAN, EDRPOU: fmtTIN, CounterName: fmtName,
	}
	info := bank.ClientInfo{
		ID: "cid-1", Name: fmtName, WebHookURL: fmtHook,
		Accounts: bank.Accounts{acc}, Jars: bank.Jars{jar},
		ManagedClients: bank.ManagedClients{mc},
	}
	hidden := []string{fmtName, fmtIBAN, fmtMask, fmtTIN, fmtText, "tenant-secret", fmtSendID}
	for _, v := range []any{
		acc, &acc, mc, jar, tx, info, &info,
		bank.Accounts{acc}, bank.Transactions{tx}, bank.Jars{jar}, bank.ManagedClients{mc},
	} {
		assertPrintedWithout(t, v, hidden...)
	}
	if got, want := fmt.Sprint(acc), "{id:acc-1 type: currency:"; !strings.HasPrefix(got, want) {
		t.Errorf("Sprint(Account) = %q, want prefix %q", got, want)
	}
}

// The response types are decoded from and re-encoded to JSON by
// applications; masking must not touch that.
func TestFormatLeavesJSONAlone(t *testing.T) {
	acc := bank.Account{AccountID: "acc-1", IBAN: fmtIBAN}
	b, err := json.Marshal(acc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), fmtIBAN) {
		t.Errorf("json lost the IBAN: %s", b)
	}
}

func TestFormatMasksClientSendAndReceiptIDs(t *testing.T) {
	const (
		clientID  = "clientIdValue7Qx"
		sendID    = "sendIdValue7Qx"
		receiptID = "receiptIdValue7Qx"
	)
	for _, v := range []any{
		bank.ClientInfo{ID: clientID},
		bank.ManagedClient{ID: clientID},
		bank.Account{AccountID: "acc-1", SendID: sendID},
		bank.Jar{ID: "jar-1", SendID: sendID},
		bank.Transaction{ID: "tx-1", ReceiptID: receiptID},
	} {
		assertPrintedWithout(t, v, clientID, sendID, receiptID)
	}
	if got := fmt.Sprint(bank.ClientInfo{ID: clientID}); !strings.HasPrefix(got, "{clientId:*** ") {
		t.Errorf("Sprint(ClientInfo) = %q", got)
	}
}

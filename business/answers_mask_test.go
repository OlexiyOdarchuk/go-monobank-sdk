package business

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// The types that read answers print nothing of what they hold.
func TestAnswerTypesAreMasked(t *testing.T) {
	acc := Account{IBAN: "MARK"}
	item := StatementItem{ID: "MARK", CounterName: "MARK"}
	for _, v := range []any{
		accountAnswer{Account: acc},
		balancePointAnswer{BalancePoint: BalancePoint{Date: "MARK"}},
		statementRow{StatementItem: item},
		statementKey{item: item, debit: StatementUltimateDebit{Name: "MARK"}},
		contactsAnswer{Contacts: rowerr.List[Contact]{Rows: Contacts{{ID: "MARK"}}}},
		rowerr.List[Contact]{Raw: []json.RawMessage{[]byte(`"MARK"`)}},
		recipientsAnswer{SalaryRegistryRecipientSearchResponse: SalaryRegistryRecipientSearchResponse{RegistryID: "MARK"}},
		statementPage{items: StatementItems{item}},
		uploadAnswer{BatchPayslipResponse: BatchPayslipResponse{Period: "MARK"}},
		importStatusAnswer{ImportStatusResponse: ImportStatusResponse{Period: "MARK"}},
		sendAnswer{SendResult: SendResult{Period: "MARK"}},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			assert.Contains(t, fmt.Sprintf(verb, v), "***", "%T %s", v, verb)
			assert.NotContains(t, fmt.Sprintf(verb, v), "MARK", "%T %s", v, verb)
		}
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("m", "v", v)
		assert.Contains(t, buf.String(), `"v":"***"`, "%T", v)
	}
}

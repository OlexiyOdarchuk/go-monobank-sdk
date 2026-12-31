package corporate

import (
	"encoding/json"
	"net/http"
	"reflect"
	"sync"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// eventModels describes a statement event for the reports of undocumented
// API behaviour.
var eventModels = sync.OnceValue(func() *undoc.Registry {
	r := undoc.NewRegistry()
	r.Keys(reflect.TypeFor[bank.Transaction](), reflect.TypeFor[bank.Transaction]())
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)

	return r
})

// look looks at a verified body for undocumented API behaviour. The
// application gets every body as it came, so nothing else here reads a
// statement event with the SDK's types. A body without a type has no model.
func (h *BankRequestHandler) look(r *http.Request, body []byte) *undoc.Sighting {
	if undoc.Stopped() {
		return nil
	}
	var event struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(body, &event) != nil {
		return nil
	}
	d := undoc.Delivery{
		Where: undoc.WebhookStatement, Via: undocopt.Via(h.opts.Keys), Models: eventModels(),
		Header: r.Header, Model: reflect.TypeFor[webhook.Response](), Body: body,
	}
	if event.Type == statementItemType {
		return d.Raw()
	}

	return d.UnknownType(event.Type, undoc.PassedRawToOnRequest)
}

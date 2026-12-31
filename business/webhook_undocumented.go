package business

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"sync"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// webhookBody is the body of a payment webhook, for the reports of
// undocumented API behaviour and the keys that they show.
type webhookBody struct {
	Version json.RawMessage `json:"version"` // not read by the SDK
	Payment WebhookPayment  `json:"payment"`
}

// LogValue implements [slog.LogValuer] with the masked view of the payment.
func (b webhookBody) LogValue() slog.Value {
	return slog.GroupValue(slog.Attr{Key: "payment", Value: b.Payment.LogValue()})
}

// Format prints, for every verb, the masked view that LogValue gives slog.
func (b webhookBody) Format(f fmt.State, verb rune) { redact.Format(f, verb, b.LogValue()) }

// webhookModels describes webhookBody.
var webhookModels = sync.OnceValue(func() *undoc.Registry {
	r := undoc.NewRegistry()
	undoc.Enum(r, OperationDone, OperationPending, OperationDeclined)
	r.Leaf(reflect.TypeFor[json.Number](), undoc.Number)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)

	return r
})

// webhookDelivery is a verified delivery for the reports.
func webhookDelivery(h http.Header, body []byte) undoc.Delivery {
	return undoc.Delivery{
		// The access token and the signature are checked with secrets that only
		// the bank has besides the company, and there is no client.
		Where: undoc.WebhookBusiness, Via: undoc.Via{KeysFromBank: true}, Models: webhookModels(),
		Header: h, Model: reflect.TypeFor[webhookBody](), Body: body,
	}
}

// lookAtWebhook looks at a verified delivery for undocumented API behaviour
// before the application gets it. An event of a type the specification does
// not list is not looked at: the type comes in a header, which a report has
// no place for.
func lookAtWebhook(d undoc.Delivery, event *WebhookEvent, unparsed *UnparsedWebhook) *undoc.Sighting {
	switch {
	case unparsed == nil:
		return d.Values(webhookBody{Payment: event.Payment})
	case unparsed.unknownType():
		return nil
	default:
		return d.Unparsed()
	}
}

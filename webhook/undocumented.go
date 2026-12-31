package webhook

import (
	"net/http"
	"reflect"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// delivered is a verified delivery for the reports of undocumented API
// behaviour.
func (h *Handler) delivered(r *http.Request, body []byte) undoc.Delivery {
	if undoc.Stopped() {
		return undoc.Delivery{} // nothing looks at it any more
	}
	model := reflect.TypeFor[Response]()
	if isPayment(body) {
		model = reflect.TypeFor[paymentFields]()
	}

	return undoc.Delivery{
		Where: undoc.WebhookStatement, Via: undocopt.Via(h.opts.Keys), Models: models(),
		Header: r.Header, Model: model, Body: body,
	}
}

// typeOf is the type of an event for a report of an unknown one; "" when it
// is one the SDK knows or cannot be told, and then there is no report.
func typeOf(body []byte) string {
	if undoc.Stopped() {
		return ""
	}
	name, _ := unknownType(body)

	return name
}

package webhook

import (
	"encoding/json"
	"net/http"
	"reflect"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// delivered is a verified delivery for the reports of undocumented API
// behaviour.
func (h *Handler) delivered(r *http.Request, body []byte) undoc.Delivery {
	model := reflect.TypeFor[Response]()
	if isPayment(body) {
		model = reflect.TypeFor[paymentFields]()
	}

	return undoc.Delivery{
		Where: undoc.WebhookStatement, Via: undocopt.Via(h.opts.Keys), Models: models(),
		Header: r.Header, Model: model, Body: body,
	}
}

// typeOf is the "type" of a body, or "" when it has none that is a string.
func typeOf(body []byte) string {
	var event struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(body, &event) != nil {
		return ""
	}

	return event.Type
}

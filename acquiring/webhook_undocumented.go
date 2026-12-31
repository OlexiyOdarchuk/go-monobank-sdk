package acquiring

import (
	"net/http"
	"reflect"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// delivered is a verified delivery for the reports of undocumented API
// behaviour.
func (h *WebhookHandler) delivered(r *http.Request, body []byte) undoc.Delivery {
	if undoc.Stopped() {
		return undoc.Delivery{} // nothing looks at it any more
	}
	var via undoc.Via
	if c, ok := h.opts.Keys.(*Client); ok && c != nil {
		via = undoc.Via{Options: undocopt.Changed(&c.c, BaseURL), KeysFromBank: true}
	}

	return undoc.Delivery{
		Where: undoc.WebhookAcquiring, Via: via, Models: undocumented().Models,
		Header: r.Header, Model: reflect.TypeFor[InvoiceStatusResponse](), Body: body,
	}
}

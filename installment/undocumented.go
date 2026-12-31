package installment

import (
	"net/http"
	"reflect"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
)

// callbackModels describes the callback for the reports of undocumented API
// behaviour.
var callbackModels = sync.OnceValue(func() *undoc.Registry {
	r := undoc.NewRegistry()
	undoc.Enum(r, StateSuccess, StateFail, StateInProcess)
	undoc.Enum(r, SubActive, SubDone, SubReturned, SubWaitingForClient, SubWaitingForStoreConfirm,
		SubClientNotFound, SubExceededSumLimit, SubPayPartsAreNotAcceptable, SubExistsOtherOpenOrder,
		SubNotEnoughMoneyForDebit, SubClientPushTimeout, SubFraudRejected, SubRejectedByClient, SubRejectedByStore,
		SubFail, SubRestrictedByRisks, SubConfirmTimeExpired)

	return r
})

// delivered is a verified callback for the reports of undocumented API
// behaviour. Its signature is made with the store's secret, which the
// application gives, so the callback may be its own.
func (h *CallbackHandler) delivered(r *http.Request, body []byte) undoc.Delivery {
	if undoc.Stopped() {
		return undoc.Delivery{} // nothing looks at it any more
	}
	return undoc.Delivery{
		Where: undoc.WebhookInstallment, Via: undoc.Via{Options: h.opts.Client.changed()},
		Models: callbackModels(), Header: r.Header, Model: reflect.TypeFor[OrderStateInfo](), Body: body,
	}
}

// changed is which of the settings that keep a report from being sent differ
// from those of a client that New makes.
func (c *Client) changed() (opts undoc.Options) {
	// Compared with a new client, not with fixed values, so that a change of
	// the default does not make every client a changed one.
	def, err := New("store", "secret")
	if err != nil || c.baseURLSet || c.baseURL != def.baseURL {
		opts |= undoc.OptBaseURL
	}
	if c.allowInsecureBaseURL {
		opts |= undoc.OptInsecureBaseURL
	}
	if err != nil || c.h == nil || c.h.Transport != def.h.Transport || transport.Replaced() ||
		c.h.Timeout != def.h.Timeout || c.h.Jar != def.h.Jar {
		opts |= undoc.OptHTTPClient
	}

	return opts
}

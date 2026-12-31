package installment

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sync"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/retry"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/useragent"
)

// undocumented is what the package knows of its answers and of the callback,
// for the reports of undocumented API behaviour.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	order := reflect.TypeFor[RequestWithOrderIdentifier]()
	letter, client := reflect.TypeFor[OrderDataRequest](), reflect.TypeFor[ValidateClientRequest]()

	return &undocopt.Package{
		Client: undoc.ClientInstallment, Models: describeModels(), KnownError: knownError,
		Requests: map[string]reflect.Type{
			"POST /api/order/create":                       reflect.TypeFor[CreateOrderRequest](),
			"POST /api/order/state":                        order,
			"POST /api/order/confirm":                      order,
			"POST /api/order/reject":                       order,
			"POST /api/order/info":                         order,
			"POST /api/order/data":                         order,
			"POST /api/order/check/paid":                   order,
			"POST /api/order/return":                       reflect.TypeFor[ReturnRequest](),
			"POST /api/store/report":                       reflect.TypeFor[DailyReportRequest](),
			"POST /api/client/validate":                    client,
			"POST /api/v2/client/validate":                 client,
			"POST /api/order/guarantee/letter":             letter,
			"POST /api/order/data/for/guarantee/letter":    letter,
			"POST /api/v2/order/data/for/guarantee/letter": letter,
			"POST /api/v1/qr/cart":                         reflect.TypeFor[CreateQRCartRequest](),
			"POST /api/v1/qr/cart/cancel":                  reflect.TypeFor[CancelQRCartRequest](),
		},
	}
})

func describeModels() *undoc.Registry {
	r := undoc.NewRegistry()
	undoc.Enum(r, SourceInternet, SourceStore, SourceCheckout, SourceMarketplace)
	undoc.Enum(r, StateSuccess, StateFail, StateInProcess)
	undoc.Enum(r, SubActive, SubDone, SubReturned, SubWaitingForClient, SubWaitingForStoreConfirm,
		SubClientNotFound, SubExceededSumLimit, SubPayPartsAreNotAcceptable, SubExistsOtherOpenOrder,
		SubNotEnoughMoneyForDebit, SubClientPushTimeout, SubFraudRejected, SubRejectedByClient, SubRejectedByStore,
		SubFail, SubRestrictedByRisks, SubConfirmTimeExpired)

	// A sum in hryvnias, which may have kopecks after the point.
	r.Leaf(reflect.TypeFor[Money](), undoc.Number)

	return r
}

// knownError reports whether body has the message of the API's errors.
func knownError(body []byte) bool {
	var parsed struct {
		Message string `json:"message"`
	}

	return json.Unmarshal(body, &parsed) == nil && !isBlank(parsed.Message)
}

// ReadsAs says which type a report gives.
func (*percent) ReadsAs() reflect.Type { return reflect.TypeFor[float64]() }

// ReadsAs says which type a report gives.
func (*sum) ReadsAs() reflect.Type { return reflect.TypeFor[Money]() }

// ReadsAs says which type a report gives.
func (*soft[T]) ReadsAs() reflect.Type { return reflect.TypeFor[T]() }

// ReadsAs says which type a report gives.
func (*letterText) ReadsAs() reflect.Type { return reflect.TypeFor[string]() }

// ReadsAs says which type a report gives.
func (*letterAmount) ReadsAs() reflect.Type { return reflect.TypeFor[Money]() }

// ReadsAs says which type a report gives.
func (*letterCount) ReadsAs() reflect.Type { return reflect.TypeFor[int]() }

// watched is ctx of a call that keeps its answer for the reports. done is for
// the end of the call; it does nothing when the method that called has its own.
func watched(ctx context.Context) (_ context.Context, done func()) {
	if undocopt.From(ctx) != nil {
		return ctx, func() {}
	}
	ctx, seen := undocopt.Watch(ctx)

	return ctx, seen.Done
}

// answered gives seen the answer resp to the request with body.
func (c *Client) answered(seen *undocopt.Answer, resp *http.Response, path string, body []byte, attempt int) {
	if seen == nil {
		return
	}
	seen.Set(undocopt.Response{
		Package: undocumented, Method: http.MethodPost, Path: path, Status: resp.StatusCode,
		Parts: func(*undocopt.Package) undoc.SeenParts {
			return undoc.SeenParts{Options: c.options(), Attempt: attempt, Header: resp.Header, RequestBody: body}
		},
	})
}

// modelOf is what a report compares an answer decoded into out with.
func modelOf(out any, err error) any {
	if w, ok := out.(*wire); ok {
		if err != nil {
			return reflect.New(w.typ()).Interface()
		}

		return w.dst
	}
	if w, ok := out.(answerWire); ok {
		return w.model()
	}

	return out
}

// options are the names of the options that the client was made with.
func (c *Client) options() undoc.Options {
	opts := c.changed()
	if def := retry.Default; c.retry.MaxAttempts != def.MaxAttempts || c.retry.BaseDelay != def.BaseDelay || c.retry.MaxDelay != def.MaxDelay {
		opts |= undoc.OptRetry
	}
	if c.userAgent != useragent.Default() {
		opts |= undoc.OptUserAgent
	}

	return opts
}

// delivered is a verified callback for the reports of undocumented API
// behaviour. Its signature is made with the store's secret, which the
// application gives, so the callback may be its own.
func (h *CallbackHandler) delivered(r *http.Request, body []byte) undoc.Delivery {
	if undoc.Stopped() {
		return undoc.Delivery{} // nothing looks at it any more
	}
	return undoc.Delivery{
		Where: undoc.WebhookInstallment, Via: undoc.Via{Options: h.opts.Client.changed()},
		Models: undocumented().Models, Header: r.Header, Model: reflect.TypeFor[OrderStateInfo](), Body: body,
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

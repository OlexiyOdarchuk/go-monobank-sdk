// Package acquiring is the Go client for monobank's acquiring API
// (api.monobank.ua/api/merchant/*). It covers:
//
//   - invoices, holds, QR cash desks, tokenized cards (wallet);
//   - recurring payments (subscriptions: create/edit/remove/
//     status/list/payments);
//   - the monopay button: importing/removing/listing merchant keys;
//   - payment splitting (split receivers) and T2P terminals
//     (terminal-on-a-smartphone), including the status of a single
//     T2P payment by the integrator's own id;
//   - refunds on physical POS terminals (by the RRN of the original
//     transaction);
//   - periodic statements, fiscal checks, receipts, submerchants.
//
// Authorization is a single X-Token issued for a specific merchant.
// This token is NOT the Personal API token and NOT the business
// (corp-api) token — keep them separate. The exception is testing: the
// test token is the one issued at https://api.monobank.ua/, on the same
// host and paths. Declare it with [WithMode]; the client then refuses
// the calls that are known to go wrong with it (see [ErrTestMode]).
//
// Webhook verification uses ECDSA-SHA256 with NIST P-256 (an ASN.1
// DER signature in the X-Sign header). The key from [Client.PubKey]
// arrives as base64(PEM(SPKI)); [ServerKey.Public] / [ParsePubKey]
// strips both wrappers and returns a ready *ecdsa.PublicKey for
// [VerifyWebhook].
//
// Typical scenarios:
//
//   - Single-step debit: [Client.CreateInvoice] with
//     PaymentType: PaymentDebit → show inv.PageURL → wait for the
//     webhook or poll [Client.InvoiceStatus].
//   - Auth-then-capture: [Client.CreateInvoice] with PaymentType:
//     PaymentHold → the client pays → status "hold" →
//     [Client.FinalizeInvoice] captures the authorized amount, or
//     [Client.FinalizeInvoicePartial] a part of it.
//   - Recurring via tokenization: the first invoice with
//     SaveCardData.SaveCard; the success webhook brings back
//     WalletData.CardToken — subsequent charges go via
//     [Client.WalletPayment].
//   - Subscriptions (recurring payments):
//     [Client.SubscriptionCreate] → the client pays the first time →
//     the bank charges the rest automatically per interval. Listen
//     on WebHookURLs.ChargeURL / StatusURL.
//   - QR cash desks: [Client.QRList] / [Client.QRDetails] /
//     [Client.QRResetAmount] for terminal-like scenarios.
//   - Refunds: [Client.CancelInvoice] (full) or
//     [Client.CancelInvoicePartial] (partial); for a sale
//     made on a physical POS terminal there is no invoiceId, so the
//     refund goes through [Client.POSTransactionCancelWithResponse] by RRN.
//   - T2P payments: the callbackSuccess/callbackFail webhook is the
//     main channel; [Client.T2PPaymentStatus] is the fallback when it
//     is missed.
//   - Reconciliation: [Client.Statement] for a period; only a row
//     with [StatusSuccess] is a paid invoice. No status shows a
//     refund: refunds are only in the row's CancelList.
//
// # Unknown outcomes
//
// The client sends the calls that charge, refund, capture, create or
// close an invoice once, whatever the retry options. A retry layer of
// your own (a retrying round tripper, [monobank.WithHTTPDoer], a proxy)
// can still repeat one. If you have such a layer, any error after sending
// means unknown, and neither a 4xx, a [StatusFailure] answer nor a
// [StatusFailure] entry closes an attempt: go to rule 4.
//
//  1. One open attempt. Before a new charge for an order, every earlier
//     invoice whose ID you know must be closed: [InvoiceFailure],
//     [InvoiceExpired], [InvoiceReversed] with the whole amount returned
//     (add up the [StatusSuccess] entries of CancelList), or invalidated
//     with [Client.RemoveInvoice] and then not [InvoiceProcessing],
//     [InvoiceHold] or [InvoiceSuccess]. One in [InvoiceCreated] can still
//     be paid. The docs do not say this about [InvoiceFailure], so call
//     [Client.RemoveInvoice] for it too if the buyer has its page, then
//     check the status again.
//  2. A lost response (no answer, 408, 5xx) means unknown, not
//     failed: [monobank.MayHaveBeenDone] is true for its error. The exception is an error for which [monobank.NotSent] is
//     true: the request certainly did not reach the bank, and the attempt
//     is closed. Give every attempt a new Reference, stored with the order
//     before sending. Look at all rows with that Reference in
//     [Client.Statement], from before the first attempt until now, with
//     the code the invoice was created with; for a QR cash desk read
//     [Client.QRDetails] first, or a payment made between the two reads
//     shows in neither. [StatusSuccess] proves a payment if the row
//     has the amount and the currency of the attempt too, and its InvoiceID
//     when you know it. [StatusHold] and
//     [StatusProcessing] are followed by invoice ID, [StatusFailure]
//     closes the attempt only if its Reference was sent once. Nothing
//     found, or a failed read, is still unknown: do not charge again, look
//     later, then rule 4.
//  3. Refunds. Give every attempt of a refund its own new ExtRef, stored
//     before sending together with your own ID of that refund. Look up all
//     its attempts in CancelList of [Client.InvoiceStatus]. A
//     [StatusSuccess] entry for any of them: the refund is done, send
//     nothing more for it. [StatusProcessing]: wait. Send a new attempt
//     only when every earlier one has failed: by its own answer (status
//     [StatusFailure], or a 4xx other than 408), or by a
//     [StatusFailure] entry with its ExtRef, if that ExtRef was sent once.
//     The bank documents no deduplication by ExtRef. An attempt in
//     [StatusProcessing], or one that none of this explains, blocks every
//     new refund of that invoice, partial ones included: look later; if it
//     stays unknown, rule 4.
//  4. Way out. A person checks an attempt that stays unknown in the
//     merchant cabinet or with the bank's support. Record the answer: the
//     attempt then counts as done or failed. Exception: after a lost
//     [Client.CreateInvoice] without QrID you can create a new invoice,
//     since the buyer never got the lost PageURL. This does not apply to
//     [Client.PaymentDirect], [Client.WalletPayment] or
//     [Client.SyncPayment]: they charge at once.
//
// # Unusable answers
//
// A 200 can still lack what the caller needs. A call checks that and
// returns an error that matches [monobank.ErrEmptyResponse] when a field is
// absent, null or blank; the text names the field.
//
//   - An answer about another invoice, subscription, payment, key or QR desk
//     than the one asked for is an error wherever it has the ID, a read and
//     [Client.PollInvoice] included. The IDs are compared exactly, letter case
//     too, but for two UUIDs in [Client.T2PPaymentStatus], where the case does
//     not matter. The text has both, except for the card token of
//     [Client.DeleteCard] and the wallet ID of [Client.Wallet]. A read returns
//     nothing with it. One that did not come is an error only where the docs
//     promise it.
//   - A list needs its field: without it the answer does not say that there is
//     nothing. null is an empty list. Only [Client.Terminals] may lack it, as
//     the docs say, and an answer whose pagination has a totalItems of 0.
//   - A write needs the ID and the status it returns, or the ID and the
//     PageURL. Its error says that the operation may have been done, names
//     its ID if it is known, and comes with what could be read of the
//     answer. Treat it as a lost response, see "Unknown outcomes". The
//     same goes for an answer that broke off, or was longer than
//     [monobank.WithMaxResponseSize], unless a whole JSON object, list
//     or string came before that.
//   - A write whose 200 has no body in the docs, such as
//     [Client.RemoveInvoice], needs nothing: an empty body, a 204 and any whole
//     JSON value without the ID of something else and without one of the fields
//     of the next point are a success. Any
//     other body, such as an HTML page of a proxy, is an error that says the
//     operation may have been done. So is one that broke off, even before its
//     first byte, since it could have held one; it matches the cause.
//   - An errCode, an errorCode or an errorDescription in a 200 is a
//     [*monobank.APIError] with that code or text, not
//     [monobank.ErrEmptyResponse], whatever stands beside it: [Code] and the
//     predicates such as [IsNotFound] read the errCode. For a write the outcome is
//     still unknown, and if the ID of what it made is there too, the result
//     comes with the error. In [Client.InvoiceStatus], [Client.SyncPayment],
//     [Client.PaymentDirect] and [Client.WalletPayment] the errCode tells why a
//     payment failed: there it is the ErrCode of the answer, and an error only
//     with nothing else in the body.
//   - A row with money needs its ID, status, amount and currency, as far as
//     the docs require them there. [Client.Statement],
//     [Client.SubscriptionList], [Client.SubscriptionPayments],
//     [Client.Wallet] (a card needs its token and masked number) and the
//     refund history of [Client.InvoiceStatus] leave out a row that cannot
//     be read and return the others together with an error.
//   - A FinalAmount of [Client.InvoiceStatus], and a ProfitAmount or an
//     AgentFee of a statement row, may be absent, but one that cannot be
//     read is such an error too. So may the status and the amount of
//     [Client.T2PPaymentStatus] and [Client.POSTransactionCancelStatus]; there
//     nothing comes with the error.
//   - Any other field may be absent or unreadable, dates included, and is
//     then empty.
//
// # Helpers
//
// Beyond the raw endpoints, the package ships server-side batteries for
// the common production tasks:
//
//   - [NewWebhookHandler] — a ready http.Handler that loads the key on
//     the first webhook (or in [WebhookHandler.Warm]), verifies X-Sign,
//     refreshes the key on rotation, optionally checks freshness,
//     skips redeliveries via [Deduper] or [ContextDeduper], and runs
//     your callback.
//   - [Client.PollInvoice] — poll to a terminal status when a webhook
//     is missed (and the way to see "expired" for most unpaid invoices,
//     which get no webhook for it).
//   - [ReconcileStatement] — diff a statement against local records.
//   - [SignMonoPayOrder] — sign an order for the monopay button;
//     [ParseMonoPayPrivateKey] reads the merchant's key.
//   - [NewBasket] / [NewBasketItem] — build a validated basket order
//     (required code, total = qty*sum).
//   - [AsAPIError] / [IsNotFound] / [IsTooManyRequests] … — typed
//     {errCode, errText} errors with predicate helpers.
//   - [ClassifyCharge] / [ClassifyChargeWithPaid] /
//     [ClassifySubscription] — classify subscription events into
//     grace-driving [SubscriptionHealth] states.
//
// The direct-PAN flows ([Client.PaymentDirect], [Client.SyncPayment])
// require PCI DSS scope — the merchant must operate, or proxy
// through, a certified environment that may accept raw card data.
package acquiring

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/acquiringopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrEmptyID is returned when an identifier the request cannot do
// without is empty or blank: a query parameter (invoiceID,
// subscriptionID, qrID, splitReceiverID, cancelRef, externalPaymentID,
// cardToken), an identifier in a request body (invoiceID, subscriptionID,
// qrID, keyID, the RRN of [Client.POSTransactionCancelWithResponse]), or
// the request id of [SignMonoPayOrder]. An empty or blank id is refused
// before the request, and so is a CardToken, GToken or AToken of
// [Client.WalletPayment] that is blank without being empty. Any other is
// sent as given, with the whitespace around it. The error is wrapped and
// names the argument or field, so compare it with [errors.Is].
//
// Other body fields are mostly left to the bank to validate. The
// exceptions are amounts and periods that would change what the bank
// does: see [ErrInvalidAmount] and [ErrInvalidPeriod].
// [Client.PaymentDirect] and [Client.WalletPayment] also refuse a payment
// type they do not take: see [ErrInvalidPaymentType]. These two and
// [Client.CreateInvoice] check the limits that the spec states:
// [ErrSaveCardRequired], [ErrEmptyRedirectURL], [ErrDestinationTooLong],
// [ErrCommentTooLong], [ErrTooManyMetadata] and [ErrInvalidDiscount].
var ErrEmptyID = errors.New("acquiring: empty identifier")

// blankID reports whether id is empty or only whitespace. The id itself
// is sent untrimmed, so this only decides whether to send it.
func blankID(id string) bool { return strings.TrimSpace(id) == "" }

// emptyID is [ErrEmptyID] with the name of the argument or field, never
// its value.
func emptyID(name string) error { return fmt.Errorf("%w: %s", ErrEmptyID, name) }

// BaseURL is the acquiring API host. Override via
// [monobank.WithBaseURL] in tests.
const BaseURL = "https://api.monobank.ua"

// Client talks to api.monobank.ua/api/merchant/*. It is a wrapper
// around [monobank.Client] for HTTP plumbing (retry, transport,
// error mapping) plus typed methods and DTOs for acquiring.
type Client struct {
	c monobank.Client
	// mode is empty in a zero Client; read it through [Client.Mode].
	mode             Mode
	splitOnTestToken bool
}

// New returns a [Client] authorized with the given X-Token. Extra
// options (HTTP client, retry policy) are forwarded to
// [monobank.New]; [WithMode] declares a test token.
//
//	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))
//	out, err := cli.MerchantDetails(ctx)
func New(token string, opts ...monobank.Option) *Client {
	base := []monobank.Option{
		func(c *monobank.Client) { undocopt.SetBaseURL(c, BaseURL) },
		monobank.WithAuth(heldToken{token: &token}),
	}
	cli := &Client{c: monobank.New(append(base, opts...)...), mode: ModeProduction}

	undocopt.Install(&cli.c, undocumented)

	set := *acquiringopt.Of(&cli.c)
	if set.Mode != "" && Mode(set.Mode) != ModeProduction {
		cli.mode = ModeTest
		cli.splitOnTestToken = set.SplitOnTestToken
		acquiringopt.AddLogAttr(&cli.c, slog.String("mode", string(ModeTest)))
	}

	return cli
}

// Close releases the client's background resources (see
// [monobank.Client.Close]).
func (c *Client) Close() error { return c.c.Close() }

// TokenAuth implements [auth.Authorizer] for acquiring X-Token
// authorization.
type TokenAuth struct {
	Token string
}

// SetAuth adds X-Token to the outgoing request. A nil request is a
// no-op. An empty token is [auth.ErrEmptyToken], one that cannot be sent
// [auth.ErrInvalidToken]. It also sets Accept: application/json so the bank returns
// JSON even when content negotiation would otherwise default to
// HTML (the standard library does not send Accept by default).
func (a TokenAuth) SetAuth(r *http.Request) error {
	if r == nil {
		return nil
	}
	if err := auth.NewPersonal(a.Token).SetAuth(r); err != nil {
		return err
	}
	if r.Header.Get("Accept") == "" {
		r.Header.Set("Accept", "application/json")
	}
	return nil
}

// cmsPaths are the endpoints whose docs list the optional X-Cms and
// X-Cms-Version headers: the four operations of the acquiring spec
// (v2412) that have them among their parameters. Add a path here only
// when the spec lists the headers on that operation.
var cmsPaths = []string{
	"/api/merchant/invoice/create",
	"/api/merchant/invoice/payment-direct",
	"/api/merchant/wallet/payment",
	"/api/merchant/invoice/sync-payment",
}

// WithCMS sets the optional X-Cms (CMS name) and X-Cms-Version
// headers, which the docs ask for when you build a payment module for
// a CMS. They are added only to the endpoints that document them:
// invoice create, payment-direct, wallet/payment and sync-payment
// ([Client.SyncPayment]). The docs require neither, so a value that is empty
// or has only whitespace is left out, and the other one is sent. With a value
// that no header can carry, such as one with a line break, these four calls
// return an error and send nothing.
//
//	cli := acquiring.New(token, acquiring.WithCMS("WooCommerce", "8.9"))
//
// It chains onto the client's request hook, so pass it after any
// [monobank.WithRequestHook] — a later WithRequestHook replaces the
// hook chain.
func WithCMS(name, version string) monobank.Option {
	return func(c *monobank.Client) {
		hasName, hasVersion := strings.TrimSpace(name) != "", strings.TrimSpace(version) != ""
		if !hasName && !hasVersion {
			return
		}
		c.ChainRequestHook(func(r *http.Request) {
			if r.URL == nil || !isCMSPath(r.URL.Path) {
				return
			}
			if hasName {
				r.Header.Set("X-Cms", name)
			}
			if hasVersion {
				r.Header.Set("X-Cms-Version", version)
			}
		})
	}
}

func isCMSPath(path string) bool {
	for _, p := range cmsPaths {
		if strings.HasSuffix(path, p) {
			return true
		}
	}

	return false
}

// LogValue hides the token in slog output.
func (a TokenAuth) LogValue() slog.Value {
	return slog.StringValue(a.String())
}

// heldToken is the Authorizer [New] installs. The client keeps it in
// an unexported field, where fmt does not call methods, so the token
// sits behind a pointer to a string: fmt prints that as an address
// for every verb, whereas a pointer to a struct can be dereferenced
// and its fields printed.
type heldToken struct{ token *string }

func (h heldToken) SetAuth(r *http.Request) error { return TokenAuth{Token: *h.token}.SetAuth(r) }

// OnlySetsToken lets the root client check the token before it asks the rate
// limiter.
func (h heldToken) OnlySetsToken() {}

// String returns the masked form, without the token. An empty token
// prints as empty, so a missing setting stays visible.
func (a TokenAuth) String() string {
	return "acquiring.TokenAuth{Token:" + redact.Secret(a.Token) + "}"
}

// GoString returns the same masked form as [TokenAuth.String].
func (a TokenAuth) GoString() string { return a.String() }

// Format prints the masked form for every verb.
func (a TokenAuth) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, a.String()) }

// MarshalJSON writes the token masked, so a TokenAuth that ends up in
// a JSON dump of a configuration does not carry it.
func (a TokenAuth) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct{ Token string }{redact.Secret(a.Token)})
}

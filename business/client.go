// Package business is the Go client for corp-api.monobank.ua, the
// "API for legal-entity accounts". It is a different API from the
// Corporate Open API (sub-package [corporate]): different host,
// simpler authorization (a single X-Token), different surface (the
// company's own accounts/payments rather than delegated client data).
//
// Authorization is a single X-Token header issued from the web
// cabinet at https://web.monobank.ua/?modal=tokens. No ECDSA
// signatures.
//
// The package implements all 27 operations of corp-api 1.0.2
// in seven topics:
//
//   - Accounts: [Client.Accounts], [Client.Account],
//     [Client.AccountBalances]
//   - Statement: [Client.Statement] (paginated), [Client.Operation]
//     (a single operation)
//   - Payments: [Client.PreparePayment], [Client.PaymentState],
//     [Client.PaymentStateByReference]
//   - Payroll contacts: [Client.Contacts], [Client.SearchContacts],
//     [Client.ContactByID], [Client.CreateContact],
//     [Client.DeleteContact], [Client.DeleteContactsBatch]
//   - Salary registries: [Client.CreateSalaryRegistry],
//     [Client.SalaryRegistryTypes], [Client.SalaryRegistryStatus],
//     [Client.SearchSalaryRegistryRecipients],
//     and batch upload for large registries:
//     [Client.SubmitSalaryRegistryBatch],
//     [Client.FinalizeSalaryRegistry]
//   - Payment webhooks: [Client.SaveWebhook]
//   - Payslips: [Client.UploadPayslips], [Client.DeletePayslips],
//     [Client.ImportStatus], [Client.DeleteImport],
//     [Client.SendPayslipsToMobile], [Client.PayslipPDF]
//
// The package also receives the payment webhooks that [Client.SaveWebhook]
// registers: [NewWebhookHandler] verifies each delivery and reads the event,
// see [WebhookHandler]. [NewTokenHandler] serves the token endpoint those
// webhooks need, see [TokenHandler]. These are handlers for the application's
// own server, not operations of the list above.
//
// Idempotency: mutating endpoints with Idempotency-Key
// (PreparePayment, CreateSalaryRegistry, SubmitSalaryRegistryBatch)
// take a UUID v4 made with [NewIdempotencyKey] once for each payment,
// registry or batch, not for each attempt: repeating with the same key is
// safe.
//
// Rate limits: corp-api tracks quotas per company. The current
// remaining count is in the X-Rate-Limit-Remaining header; 429
// responses carry X-Rate-Limit-Retry-After-Seconds, which the retry
// policy waits out the same way as a standard Retry-After.
package business

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// BaseURL is the default corp-api.monobank.ua host. Override via
// [monobank.WithBaseURL] when creating a client for tests.
const BaseURL = "https://corp-api.monobank.ua"

// Client talks to corp-api.monobank.ua. It is a thin wrapper around
// [monobank.Client] — retry, transport, and error decoding do not
// need to be reimplemented; this package only adds the domain types
// and methods.
type Client struct {
	c monobank.Client
}

// New returns a [Client] authorized with the given X-Token. Extra
// options (HTTP client, retry policy etc.) are forwarded to
// [monobank.New].
//
//	cli := business.New(os.Getenv("MONO_BUSINESS_TOKEN"))
//	accs, err := cli.Accounts(ctx)
func New(token string, opts ...monobank.Option) *Client {
	base := []monobank.Option{
		func(c *monobank.Client) { undocopt.SetBaseURL(c, BaseURL) },
		monobank.WithAuth(heldToken{token: &token}),
	}
	c := &Client{c: monobank.New(append(base, opts...)...)}
	undocopt.Install(&c.c, undocumented)

	return c
}

// Close releases the client's background resources (see
// [monobank.Client.Close]).
func (c *Client) Close() error { return c.c.Close() }

// TokenAuth implements [auth.Authorizer] for corp-api X-Token
// authorization. Beyond X-Token, it sets the mandatory
// `Accept: application/json` header that corp-api expects on every
// request.
type TokenAuth struct {
	Token string
}

// SetAuth adds X-Token and Accept to the request. A nil request is a
// no-op. An empty token is [auth.ErrEmptyToken], one that cannot be sent
// [auth.ErrInvalidToken].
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
	return "business.TokenAuth{Token:" + redact.Secret(a.Token) + "}"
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

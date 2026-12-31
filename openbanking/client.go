// Package openbanking is the Go client for monobank's Open Banking
// API — the Ukrainian PSD2 / NBU implementation of the Berlin Group
// NextGenPSD2 framework (openbanking.mono.bank/ext). It covers:
//
//   - account-access consents: create, start authorisation, read,
//     read status, revoke;
//   - account information (AIS): account list, balances, paginated
//     statements;
//   - payment initiation (PIS): create, read, read status, cancel,
//     start authorisation, list authorisations, read authorisation
//     status;
//   - the sandbox-only test-certificate desk.
//
// # Authorization
//
// There is no token. The caller is authenticated by the QWAC
// certificate it presents in the TLS handshake, so every request must
// go out over a mutually-authenticated connection. Build the client
// with [NewMTLS], which takes the certificate as an argument, or build
// the transport with [NewMTLSHTTPClient] (or
// [NewMTLSHTTPClientFromFiles]) and hand it to [New] via
// [monobank.WithHTTPClient]. Without a valid QWAC the bank is
// expected to drop the connection during the handshake, which
// surfaces as a transport error rather than an HTTP status. The spec
// does declare 401 "Необхідна авторизація" on most operations without
// saying when it is returned, so handle both.
//
// The only Berlin Group protocol header the SDK adds on its own is
// X-Request-ID, which the spec marks mandatory on all fifteen
// production operations; Accept, Content-Type and User-Agent come
// from the shared client. It is
// filled with a fresh UUIDv4 per call by [RequestIDAuth]; use
// [ContextWithRequestID] to pin a specific value when correlating
// with your own tracing or with a support ticket.
//
// # Answers and errors
//
// An answer without a field the spec requires (an id, a status, the list of
// accounts or balances, the account they belong to) is an error wrapping
// [monobank.ErrEmptyResponse], not an empty value. Not checked are _links,
// which the SDK does not need: a link that cannot be read is left out. An
// account or a balance of a list that cannot be read is left out too, and the
// error, which wraps [ErrUnreadableRow], comes beside the other rows. When
// a call that creates or starts something was accepted with 201 and its
// answer cannot be used or has an errCode, an errorCode or an errorDescription,
// the error is an [AcceptedError].
//
// The text of a [monobank.APIError] is the code and the text of the bank's
// first message; see [Messages] for all of them.
//
// # Typical scenarios
//
//   - Account information: [Client.CreateConsent] listing the exact
//     accounts and rights → [Client.StartConsentAuthorisation] →
//     send the PSU to _links.scaRedirect → poll
//     [Client.ConsentStatus] until [ConsentStatus.IsValid] or
//     [ConsentStatus.IsFinal] → call [Client.Accounts],
//     [Client.Balances], [Client.TransactionsAll] with that consent
//     id.
//   - Payment initiation: [Client.CreatePayment] →
//     [Client.StartPaymentAuthorisation] → the PSU confirms (by
//     redirect, or in their own app when the approach is
//     [SCADecoupled]) → poll [Client.PaymentStatus] until
//     [TransactionStatus.IsFinal]; [TransactionStatus.IsDebited] is
//     success.
//   - Housekeeping: [Client.RevokeConsent] when the customer
//     unsubscribes, [Client.CancelPayment] while a payment is still
//     cancellable.
//   - Onboarding with a client of [NewSandbox]:
//     [Client.RequestTestCertificate] →
//     [Client.TestCertificateStatus] until the CSR is approved.
//
// # Environments
//
// The spec publishes three hosts: production ([BaseURLProduction]),
// staging ([BaseURLStage]) and one for requests about test
// certificates ([BaseURLSandbox]). A test QWAC is issued for staging,
// so consents, account information and payments are tested against
// [BaseURLStage]. The spec is not fully consistent here: two examples
// of a created consent's URL (the Location header and
// _links.startAuthorisation.href) point at the [BaseURLSandbox] host.
// Its normative text names staging, and the SDK follows that.
//
// # Response headers
//
// Two pieces of protocol data arrive in headers rather than bodies:
// ASPSP-SCA-Approach (which approach the bank chose) and Location
// (the URI of a created resource). Where the spec lists them, they are in the
// SCAApproach and Location fields of [CreateConsentResponse],
// [CreatePaymentResponse] and [StartAuthorisationResponse].
//
// For a payment authorisation the spec states that _links.scaRedirect is
// present only under the [SCARedirect] approach. It does not repeat that
// guarantee for a consent authorisation, so treat the link there as
// present-or-not rather than as a signal of the approach.
//
// # Rate limits
//
// A consent declares frequencyPerDay — a budget the TPP commits to
// itself. The spec does not document how the bank reacts when it is
// exhausted: the account-information operations declare at most
// 200/400/401/500 (the transactions read declares only 200), and the
// single 429 in the whole spec belongs to
// [Client.RequestTestCertificate]. Budget on your side rather than
// waiting for a status code to tell you. A read that keeps getting a 5xx
// but 501 and 505 is sent up to 3 times by default, so one call can spend 3 requests of
// that budget; [monobank.WithRetry](1, 0, 0) turns the repeats off.
//
// With a [monobank.KeyedLimiter] these calls use the consent id as the
// default key, so each consent has a bucket of its own; the other calls share
// the empty one. A key set with [monobank.WithLimiterKey] wins. Give the
// limiter an idleTTL above zero: without it the buckets of old consents are
// never removed.
package openbanking

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/pathid"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/repeated"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/transport"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// Base URLs of the three environments the spec publishes. Production
// is the default of [New].
//
// The hosts are given without the "/ext" prefix that the spec's
// server URLs carry, because "/ext" is already in the request paths.
// The shared [monobank.Client] puts the path of the base URL in front
// of each request path, so a base URL passed to [monobank.WithBaseURL]
// must be scheme and host only: with "/ext" in it, requests would go
// to /ext/ext/....
const (
	// BaseURLProduction is the live Open Banking host.
	BaseURLProduction = "https://openbanking.mono.bank"
	// BaseURLStage is the staging host a test QWAC is issued for.
	BaseURLStage = "https://openbanking-ext.mono.st4g3.com"
	// BaseURLSandbox is the host that serves the test-certificate
	// desk ([Client.RequestTestCertificate] and
	// [Client.TestCertificateStatus]). The spec exposes it purely for
	// that purpose and does not say whether the production operations
	// answer there. (Otherwise it appears only in examples of a
	// consent's URL; see Environments in the package documentation.)
	BaseURLSandbox = "https://ob-ext.mono.st4g3.com"
)

// pathPrefix is the "/ext" segment every operation of this API sits
// under. See the base-URL constants for why it is not part of them.
const pathPrefix = "/ext"

// Input-validation sentinels. They are all raised before anything is
// written to the socket: the bank answers a missing mandatory header
// or path segment with an opaque 400, and a wasted round-trip against
// a consent's frequencyPerDay budget is worse than a local error.
//
// These are for what is missing. A value that is there and does not have
// the form of the spec is [ErrInvalidRequest].
var (
	// ErrEmptyID is returned when a path-parameter identifier
	// (consentId, accountId, paymentId, authorisationId) is empty, only
	// whitespace, "." or "..", when paymentProduct is empty, "." or "..",
	// and when the CSR given to [Client.TestCertificateStatus] is empty or
	// only whitespace. That whitespace counts as empty is the SDK's own
	// rule: such an identifier names nothing. A paymentProduct of
	// whitespace is [ErrInvalidRequest], like any other the spec does not
	// list.
	ErrEmptyID = errors.New("openbanking: empty identifier")
	// ErrNilRequest is returned by methods that take a request body
	// when it is nil.
	ErrNilRequest = errors.New("openbanking: request body is nil")
	// ErrMissingConsentID is returned when [AccountOptions.ConsentID]
	// is empty or only whitespace. The Consent-ID header is mandatory on every
	// account-information call.
	ErrMissingConsentID = errors.New("openbanking: Consent-ID is required")
	// ErrMissingPSUIPAddress is returned when
	// [InitiationOptions].PSU.IPAddress is empty — the
	// PSU-IP-Address header is mandatory when creating a consent or a
	// payment.
	ErrMissingPSUIPAddress = errors.New("openbanking: PSU-IP-Address is required")
	// ErrMissingBookingStatus is returned when
	// [TransactionsOptions.BookingStatus] is empty — the
	// bookingStatus query parameter is mandatory.
	ErrMissingBookingStatus = errors.New("openbanking: bookingStatus is required")
	// ErrNoClientCert is returned by [NewMTLSHTTPClient] when the
	// certificate or key PEM is empty. Starting a client without a
	// QWAC only defers the failure to the first TLS handshake.
	ErrNoClientCert = errors.New("openbanking: client certificate and key are required")
	// ErrInvalidCA is returned by [NewMTLSHTTPClient] when
	// [MTLSConfig.RootCAsPEM] contains no parsable certificate.
	ErrInvalidCA = errors.New("openbanking: no certificates found in RootCAsPEM")
	// ErrOutcomeUnknown is wrapped, together with the bank's answer and
	// the error of the status read, in the error of a request that an
	// earlier attempt may have applied: it is not known whether the
	// change was made. Read the state back before repeating or giving
	// up on it. See [Client.CancelPayment] and [Client.RevokeConsent].
	// [monobank.MayHaveBeenDone] is true for it, and for other errors that
	// leave the outcome open.
	ErrOutcomeUnknown = notsent.OpenSentinel("openbanking: an earlier attempt may have applied the request")
)

// Client talks to the monobank Open Banking API. It wraps
// [monobank.Client] for the HTTP plumbing (base-URL resolution,
// retries, rate limiting, error mapping, hooks) and adds the typed
// methods and DTOs of the Berlin Group surface.
type Client struct {
	c monobank.Client
}

// New returns a [Client] aimed at [BaseURLProduction].
//
// New does not require a client certificate. Every operation but the two of
// the test-certificate desk (see [NewSandbox]) authenticates in the TLS
// handshake: without a transport that presents the QWAC, the first such call
// fails there. For those operations prefer [NewMTLS], which takes the
// certificate as an argument. Use New with a transport of your own when you
// need to wrap it:
//
//	httpCli, err := openbanking.NewMTLSHTTPClientFromFiles(
//		"qwac.pem", "qwac.key", "")
//	if err != nil {
//		return err
//	}
//	httpCli.Transport = myMiddleware{next: httpCli.Transport}
//	cli := openbanking.New(
//		monobank.WithBaseURL(openbanking.BaseURLStage),
//		monobank.WithHTTPClient(httpCli),
//	)
//	defer cli.Close()
//
// Without [monobank.WithHTTPClient] the client uses the shared
// default: the settings of [http.DefaultTransport] with 10 seconds to
// connect and 60 seconds for an attempt as a whole.
//
// Extra options are forwarded to [monobank.New]. The default
// authorizer is [RequestIDAuth]; replace it via [monobank.WithAuth]
// only to control how X-Request-ID is generated.
func New(opts ...monobank.Option) *Client {
	base := []monobank.Option{
		func(c *monobank.Client) { undocopt.SetBaseURL(c, BaseURLProduction) },
		monobank.WithAuth(RequestIDAuth{}),
	}

	c := &Client{c: monobank.New(append(base, opts...)...)}
	undocopt.Install(&c.c, undocumented)

	return c
}

// NewSandbox returns a [Client] aimed at [BaseURLSandbox], for
// [Client.RequestTestCertificate] and [Client.TestCertificateStatus]. The
// desk is served without a client certificate, so none is needed. Consents,
// accounts and payments are tested with the issued certificate against
// [BaseURLStage], with a client of [NewMTLS].
//
// opts are applied after the address, as by [New].
func NewSandbox(opts ...monobank.Option) *Client {
	return New(append([]monobank.Option{monobank.WithBaseURL(BaseURLSandbox)}, opts...)...)
}

// NewMTLS returns a [Client] aimed at [BaseURLProduction] that presents
// the QWAC of cfg in every TLS handshake. The transport is the one
// [NewMTLSHTTPClient] builds, with its timeout; the errors are its
// errors, so a missing certificate is [ErrNoClientCert] here rather
// than a failed handshake on the first call.
//
//	cli, err := openbanking.NewMTLS(openbanking.MTLSConfig{
//		CertPEM: certPEM,
//		KeyPEM:  keyPEM,
//	}, monobank.WithBaseURL(openbanking.BaseURLStage))
//	if err != nil {
//		return err
//	}
//	defer cli.Close()
//
// opts are applied after the transport, as by [New]. So
// [monobank.WithHTTPClient], [monobank.WithHTTPDoer] and
// [monobank.WithRoundTripper] among them replace the transport that
// carries the certificate; to wrap it, build it with
// [NewMTLSHTTPClient] and use [New]. Hooks, retries and the other
// options do not touch the transport.
func NewMTLS(cfg MTLSConfig, opts ...monobank.Option) (*Client, error) {
	httpCli, err := NewMTLSHTTPClient(cfg)
	if err != nil {
		return nil, err
	}

	return New(append([]monobank.Option{monobank.WithHTTPClient(httpCli)}, opts...)...), nil
}

// Close releases the client's background resources (see
// [monobank.Client.Close]).
func (c *Client) Close() error { return c.c.Close() }

// requestIDKey is the context key carrying a caller-chosen
// X-Request-ID.
type requestIDKey struct{}

// ContextWithRequestID pins the X-Request-ID of every call made with
// the returned context, instead of letting [RequestIDAuth] mint one.
//
// Use it to stitch a bank-side request to your own trace, or to
// repeat a call under the id a support ticket refers to. The value has
// to be a UUID, as the spec types the header: 8-4-4-4-12 hexadecimal
// digits with hyphens, of any version. Another value fails the call with
// [ErrInvalidRequest], nothing sent, and an empty one is as none. It must
// be unique per call, so do not reuse one context across unrelated
// requests.
func ContextWithRequestID(ctx context.Context, id string) context.Context {
	if ctx == nil {
		return nil // the call refuses it with an error
	}

	return context.WithValue(ctx, requestIDKey{}, id)
}

// ownRequestID returns ctx without the id of [ContextWithRequestID]: the spec
// makes the id unique to one call, so a second request of the same method
// needs another.
func ownRequestID(ctx context.Context) context.Context {
	return ContextWithRequestID(ctx, "")
}

// requestIDFromContext returns the pinned id, if any.
func requestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)

	return id
}

// RequestIDAuth implements [auth.Authorizer] for an API whose only
// per-request header is X-Request-ID. The credentials themselves live
// in the TLS handshake, so this type carries no secret — it exists
// because the header is mandatory on fifteen of the seventeen
// operations and forgetting it turns every call into a 400.
//
// The generated id stays stable across the SDK's internal retries:
// [monobank.Client.Do] calls SetAuth on every attempt, with the headers
// it set before, and SetAuth keeps an X-Request-ID that is already there. So
// the generator runs once per call, and a retried request reaches the
// bank under the id it was first sent with.
type RequestIDAuth struct {
	// NewRequestID overrides the generator. The zero value uses a
	// random UUIDv4. The spec's format is a UUID of any version; what is
	// not one fails the call with [ErrInvalidRequest], nothing sent.
	NewRequestID func() string
}

// SetAuth adds X-Request-ID to the outgoing request unless the caller
// already set one (directly, or through [ContextWithRequestID]). It
// also sets Accept: application/json, because the standard library
// sends no Accept header at all and the bank is free to content
// negotiate its way to something else. An id that is not a UUID,
// wherever it came from, is [ErrInvalidRequest].
func (a RequestIDAuth) SetAuth(r *http.Request) error {
	if r == nil {
		return nil
	}
	id := r.Header.Get(HeaderRequestID)
	if id == "" {
		id = requestIDFromContext(r.Context())
	}
	if id == "" {
		id = a.newID()
	}
	if err := checkRequestID(id); err != nil {
		return err
	}
	r.Header.Set(HeaderRequestID, id)
	if r.Header.Get("Accept") == "" {
		r.Header.Set("Accept", "application/json")
	}

	return nil
}

// newID returns the configured generator's value, or a UUIDv4.
func (a RequestIDAuth) newID() string {
	if a.NewRequestID != nil {
		return a.NewRequestID()
	}

	return newUUIDv4()
}

// LogValue keeps slog output terse and stable.
func (a RequestIDAuth) LogValue() slog.Value {
	return slog.StringValue("openbanking.RequestIDAuth{}")
}

// Format prints, for every verb, the masked view that
// [RequestIDAuth.LogValue] gives slog.
func (a RequestIDAuth) Format(f fmt.State, verb rune) { redact.Format(f, verb, a.LogValue()) }

// newUUIDv4 formats 16 random bytes as a version-4 UUID. The SDK
// carries no UUID dependency, and this is the only place that needs
// one.
func newUUIDv4() string {
	var b [16]byte
	// crypto/rand.Read fills b entirely or crashes the process; it
	// never reports a partial read, so there is no error to handle.
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant RFC 4122

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func badPathSegment(s string) bool { return pathid.InvalidSegment(s) }

func badID(id string) bool { return pathid.Invalid(id) }

// remove sends req, a DELETE, and reads the state back with done when the
// error leaves open whether an earlier attempt was carried out.
func (c *Client) remove(req *http.Request, done func(ctx context.Context) (bool, error)) error {
	outcome, err := repeated.Send(req, func(req *http.Request) error { return c.do(req, nil, http.StatusNoContent) })
	if outcome == repeated.Plain {
		return err
	}
	var ok bool
	gone, readErr := repeated.Read(ownRequestID(req.Context()), func(ctx context.Context) (err error) {
		ok, err = done(ctx)

		return err
	})
	switch {
	case readErr == nil && ok:
		return nil
	case readErr == nil:
		return err
	case outcome == repeated.Gone && gone:
		return nil
	default:
		return fmt.Errorf("%w: %w; status read: %w", ErrOutcomeUnknown, err, readErr)
	}
}

// MTLSConfig describes the QWAC the TPP presents to the bank.
type MTLSConfig struct {
	// CertPEM is the PEM-encoded client certificate chain. Include
	// the intermediates: the bank validates the chain up to the
	// qualified trust-service provider that issued the QWAC.
	CertPEM []byte
	// KeyPEM is the PEM-encoded private key of CertPEM.
	KeyPEM []byte
	// RootCAsPEM optionally replaces the system trust store used to
	// verify the *bank's* certificate. Leave it nil in production;
	// it exists for staging, where the host may be served by a
	// private CA.
	RootCAsPEM []byte
	// Timeout is the per-request timeout of the returned client.
	// Zero selects [DefaultTimeout].
	Timeout time.Duration
}

// LogValue implements [slog.LogValuer] so that logging the config
// cannot spill the QWAC private key. Sizes and presence are enough to
// debug a misconfigured path; the key material never is.
func (c MTLSConfig) LogValue() slog.Value {
	key := "not set"
	if len(c.KeyPEM) > 0 {
		key = "***"
	}
	return slog.GroupValue(
		slog.Int("certPEMBytes", len(c.CertPEM)),
		slog.String("keyPEM", key),
		slog.Bool("customRootCAs", len(c.RootCAsPEM) > 0),
		slog.Duration("timeout", c.Timeout),
	)
}

// String returns the masked form of [MTLSConfig.LogValue]: sizes and
// presence, never the key.
func (c MTLSConfig) String() string { return redact.String(c.LogValue()) }

// GoString returns the same masked form as [MTLSConfig.String].
func (c MTLSConfig) GoString() string { return c.String() }

// Format prints the masked form of [MTLSConfig.String] for every verb.
func (c MTLSConfig) Format(f fmt.State, verb rune) { redact.Format(f, verb, c.LogValue()) }

// MarshalJSON leaves KeyPEM out, so a JSON dump of a configuration
// does not carry the private key. Decoding is unchanged: a KeyPEM in
// the input is still read.
func (c MTLSConfig) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		CertPEM    []byte
		RootCAsPEM []byte
		Timeout    time.Duration
	}{c.CertPEM, c.RootCAsPEM, c.Timeout})
}

// DefaultTimeout is the request timeout [NewMTLSHTTPClient] applies
// when [MTLSConfig.Timeout] is zero. It is deliberately finite: an
// http.Client with no timeout can hang a worker forever on a stalled
// TLS handshake, which is exactly how a revoked QWAC tends to fail. The
// connection has a limit of its own, 10 s.
const DefaultTimeout = transport.Timeout

// NewMTLSHTTPClient builds the *http.Client this API requires: one
// that presents the QWAC client certificate during the TLS
// handshake. Pass the result to [monobank.WithHTTPClient]. The client
// does not follow redirects; a 3xx answer comes back as a
// [monobank.APIError]. The certificate is sent whenever the server asks for
// one, also when the authorities the server names do not include its issuer.
//
// Authentication is the handshake — there is no token and no
// Authorization header. A missing, expired or revoked certificate is
// expected to make the bank tear the connection down before any HTTP
// is exchanged, giving a *url.Error wrapping a TLS alert. The spec
// also declares a 401 on most operations without saying when, so a
// [monobank.APIError] with StatusCode 401 is possible too.
func NewMTLSHTTPClient(cfg MTLSConfig) (*http.Client, error) {
	if len(cfg.CertPEM) == 0 || len(cfg.KeyPEM) == 0 {
		return nil, ErrNoClientCert
	}
	cert, err := tls.X509KeyPair(cfg.CertPEM, cfg.KeyPEM)
	if err != nil {
		return nil, fmt.Errorf("openbanking: load client certificate: %w", err)
	}

	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		// Certificates alone is not sent when the server's list of
		// authorities does not name the issuer; the call then fails without
		// a word about the certificate.
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &cert, nil },
		// The bank negotiates TLS 1.2 or better; pinning the floor
		// here keeps a caller's older default from weakening it.
		MinVersion: tls.VersionTLS12,
	}
	if len(cfg.RootCAsPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(cfg.RootCAsPEM) {
			return nil, ErrInvalidCA
		}
		tlsCfg.RootCAs = pool
	}

	// Clone the standard transport so the connection pooling, proxy
	// and HTTP/2 settings match what the rest of the SDK gets.
	def, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("openbanking: http.DefaultTransport is not *http.Transport")
	}
	tr := transport.Limit(def.Clone())
	tr.TLSClientConfig = tlsCfg

	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}

	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: noRedirect}, nil
}

// noRedirect is the CheckRedirect of the client [NewMTLSHTTPClient]
// builds: the API does not redirect, so a request stops at the first
// answer, which [monobank.Client] reports as an [monobank.APIError].
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// NewMTLSHTTPClientFromFiles is [NewMTLSHTTPClient] reading the PEMs
// off disk. caFile may be empty, in which case the system trust store
// verifies the bank's certificate.
func NewMTLSHTTPClientFromFiles(certFile, keyFile, caFile string) (*http.Client, error) {
	certPEM, err := os.ReadFile(certFile)
	if err != nil {
		return nil, fmt.Errorf("openbanking: read certificate: %w", err)
	}
	keyPEM, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("openbanking: read key: %w", err)
	}
	cfg := MTLSConfig{CertPEM: certPEM, KeyPEM: keyPEM}
	if caFile != "" {
		caPEM, caErr := os.ReadFile(caFile)
		if caErr != nil {
			return nil, fmt.Errorf("openbanking: read CA bundle: %w", caErr)
		}
		cfg.RootCAsPEM = caPEM
	}

	return NewMTLSHTTPClient(cfg)
}

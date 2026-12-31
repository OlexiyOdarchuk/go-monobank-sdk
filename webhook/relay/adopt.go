package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nilctx"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/webhook"
)

// WebhookClient reads and sets the account's webhook at the bank, for
// [Relay.AdoptExisting]. *personal.Client implements it; it must use the
// owner's token and talk to the bank itself, not to a relay.
//
// Pass the ctx of SetWebHook on to the *personal.Client that sends the
// call. Through it the relay learns that the call was not sent, or that an
// attempt before the last one may have taken effect.
//
// The relay does not see what an implementation sends by another path, or
// without this ctx. One that does so must return a [*monobank.APIError]
// with a 4xx status only when every attempt of its own was refused with a
// 4xx (but 408 and 429). Otherwise it returns an error of its own, with no
// APIError in the chain, and the relay takes the result as unknown. That
// error must not wrap the one of the *personal.Client either: if both paths
// end with one error value, such as [context.DeadlineExceeded] or a
// sentinel of a shared rate limiter, the relay cannot tell them apart.
//
// A transport or a retry layer of your own under the *personal.Client must
// not repeat the call: the SDK sees only its last answer, so a refusal of a
// repeat hides that the first request may have been carried out. The next
// AdoptExisting may then find the relay's address at the bank, and the old one
// is not kept.
type WebhookClient interface {
	ClientInfoReader
	SetWebHook(ctx context.Context, uri string) error
}

// mayHaveBeenSet reports whether the bank may have the new webhook after err,
// which SetWebHook returned: the client says so of err, or nothing rules it
// out. ctx is the one that call was made with.
func mayHaveBeenSet(ctx context.Context, call *notsent.Tracker, err error) bool {
	// Makes the last attempt an earlier one too: SetWebHook may have made more
	// calls than the one whose error it returned.
	notsent.Attempted(ctx, false)
	if notsent.IsOpen(err) || call.EarlierMayBeDone() {
		return true
	}
	if notsent.IsNotSent(err) {
		return false
	}
	api, ok := errors.AsType[*monobank.APIError](err)
	if !ok {
		return true
	}
	if api.StatusCode == http.StatusTooManyRequests {
		// The client takes it for a refusal. If it told of no such attempt,
		// the answer is of a request that the relay knows nothing of.
		return !call.Unsettled()
	}

	return !notsent.Refusal(api.StatusCode)
}

// bankError is an error of a call to the bank about its webhook, without
// the bank's text or anything else that may quote the webhook's URL.
// errors.Is sees the cause; errors.As finds a *monobank.APIError with the
// status, the error code and RetryAfter only.
type bankError struct {
	cause   error
	notSent string // why the client did not send the call, "" if it may have
}

func (e *bankError) Error() string {
	if e.notSent != "" {
		text := "nothing was sent: " + e.notSent
		if ended := e.ended(); ended != nil {
			text += ": " + ended.Error()
		}

		return text
	}
	if api, ok := e.answer(); ok {
		text := "the bank answered HTTP " + strconv.Itoa(api.StatusCode)
		if api.ErrorCode != "" {
			text += " " + api.ErrorCode
		}

		return text
	}
	if ended := e.ended(); ended != nil {
		return ended.Error()
	}
	if op, ok := errors.AsType[*net.OpError](e.cause); ok {
		return networkFailure(op)
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](e.cause); ok {
		return "the bank's certificate was not accepted"
	}
	// Such as that of a TLS handshake.
	if timed, ok := errors.AsType[net.Error](e.cause); ok && timed.Timeout() {
		return "timeout"
	}

	return "the call failed"
}

// networkFailure names the kind of a network failure in words known here: a
// transport of the application's can put any text into the fields of err.
func networkFailure(err *net.OpError) string {
	doing := "the call"
	switch err.Op {
	case "remote error", "local error": // of crypto/tls
		return "the TLS connection failed"
	case "dial", "proxyconnect", "read", "write", "close":
		switch err.Net {
		case "tcp", "tcp4", "tcp6", "udp", "udp4", "udp6", "unix":
			doing = err.Op + " " + err.Net
		}
	}
	if text := errnoText(err.Err); text != "" {
		return doing + ": " + text
	}
	if err.Timeout() {
		return doing + ": timeout"
	}
	if dns, ok := errors.AsType[*net.DNSError](err.Err); ok {
		if dns.IsNotFound {
			return doing + ": no such host"
		}

		return doing + ": DNS lookup failed"
	}

	return doing + " failed"
}

// ended is the error of a context in the cause, nil if there is none.
func (e *bankError) ended() error {
	for _, known := range []error{context.Canceled, context.DeadlineExceeded} {
		if errors.Is(e.cause, known) {
			return known
		}
	}

	return nil
}

// Format keeps every verb to Error: %#v would print the cause.
func (e *bankError) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, e.Error()) }

func (e *bankError) Is(target error) bool { return errors.Is(e.cause, target) }

func (e *bankError) As(target any) bool {
	p, ok := target.(**monobank.APIError)
	if !ok {
		return false
	}
	api, ok := e.answer()
	if ok {
		*p = api
	}

	return ok
}

func (e *bankError) answer() (*monobank.APIError, bool) {
	api, ok := errors.AsType[*monobank.APIError](e.cause)
	if !ok {
		return nil, false
	}
	clean := &monobank.APIError{StatusCode: api.StatusCode, RetryAfter: api.RetryAfter}
	if isErrorCode(api.ErrorCode) {
		clean.ErrorCode = api.ErrorCode
	}

	return clean, true
}

// isErrorCode reports whether s has the form of an error code rather than
// of a text or a URL.
func isErrorCode(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}

	return len(s) <= 64
}

// bankWebhook reads the webhook the bank has, and whether it is
// APIOptions.IngressURL.
func (r *Relay) bankWebhook(ctx context.Context, c ClientInfoReader) (raw string, here bool, err error) {
	if r.api == nil {
		return "", false, ErrNoAPI
	}
	if c == nil {
		return "", false, errors.New("relay: no client to read the bank's webhook with")
	}
	if ctx == nil {
		return "", false, nilctx.Err(ctx)
	}
	info, err := c.ClientInfo(ctx)
	if err != nil {
		return "", false, fmt.Errorf("relay: read the bank's webhook: %w", &bankError{cause: err})
	}
	if info == nil {
		return "", false, errors.New("relay: read the bank's webhook: the client returned no client-info")
	}
	u, err := url.Parse(r.api.ingress)
	if err != nil {
		return "", false, errors.New("relay: IngressURL cannot be parsed")
	}

	return info.WebHookURL, info.WebHookURL != "" && sameURL(u, info.WebHookURL), nil
}

// BankWebhookPointsHere reports whether the bank sends events to
// [APIOptions.IngressURL], for an occasional check: a program that sets
// its own webhook at the bank again takes it from the relay, which then
// gets no events. The bank allows one read of client-info per 60 s.
func (r *Relay) BankWebhookPointsHere(ctx context.Context, c ClientInfoReader) (bool, error) {
	_, here, err := r.bankWebhook(ctx, c)

	return here, err
}

// AdoptExisting puts the relay in front of the program that has the
// account's webhook now. It reads the webhook from the bank, sends it a
// GET, which must be answered with 200, adds it as a target with an empty
// filter, and sets the bank's webhook to [APIOptions.IngressURL], which
// must be served already: the bank sends it a GET too. It does nothing
// when the bank's webhook is the relay's already.
//
// The old webhook must pass the address rules of targets registered over
// HTTP; AllowPrivateTargets does not apply to it. As any target, it gets
// only the events of accounts the relay passes on.
//
// When the bank refuses the new webhook (a 4xx but 408), or the client does
// not send it at all, the target is removed again, or put back as it was if
// the relay had it, also when ctx has ended; an error in that is joined to
// the one returned. The client does not send what it refuses
// itself, such as an http IngressURL (personal.ErrInsecureWebHook) or an
// invalid option, nor a call that its rate limiter fails, also because ctx
// ended while it waited. The error then says that nothing was sent, and the
// same call fails again until the cause is gone. Only a *personal.Client
// can say so, also inside another [WebhookClient] that passes its ctx on
// and returns the error, as it is or wrapped with a single %w, not joined
// or wrapped together with another error: then the result is unknown, unless
// a [*monobank.APIError] is among them, which counts as the answer. It is
// told by the error's identity, so two calls inside one SetWebHook that end
// with the same value, such as [context.Canceled],
// [context.DeadlineExceeded] or another shared sentinel, look alike: see
// [WebhookClient] for a client that sends in more ways than one.
//
// The target is undone in the same way when the client got no connection to
// the bank, which only the transport of net/http itself can show (see
// [monobank.NotSent]): the bank still has the old webhook.
//
// A 4xx counts as a refusal only when no attempt of the call may have taken
// effect. With [monobank.WithUnsafeRetries] the client may send the call
// more than once, and when an attempt before the 4xx ended in a 5xx, for
// example, the result is unknown; after a 429 it is not. A [WebhookClient]
// of your own has to pass its ctx on for this, and to follow the rule there
// for what it sends in another way; a 429 that no *personal.Client told the
// relay of leaves the result unknown.
//
// After any other error, such as a timeout or a 5xx, the bank may have the
// new webhook already: the target stays, so that the old URL is not lost,
// the error says that the result is unknown, and [monobank.MayHaveBeenDone]
// is true for it, as for no other error of AdoptExisting. So it is when ctx
// ends once the request was given to the HTTP client. After such an error,
// and when the process stops halfway, call AdoptExisting again: it finds out
// what the bank has, and does what is left. When the bank refuses that second
// call, the target stays too, because the relay had it before the call. To give
// the adoption up instead, delete
// the target whose owner is "adopted" by its id: while its URL is served,
// it gets events as soon as the bank sends them to the relay, also after
// another webhook was adopted.
//
// Set [APIOptions.StateFile]: without it a restart after the bank switched
// loses the old webhook's URL.
//
// Calls run one after another. Once [Relay.Shutdown] was called, nothing
// is added or removed: the error is [webhook.ErrShuttingDown].
//
// No error holds the webhook's URL, so of the bank's answer it has only
// the status and the error code, and it names only the kind of a network
// failure.
func (r *Relay) AdoptExisting(ctx context.Context, c WebhookClient) error {
	if r.api == nil {
		return ErrNoAPI
	}
	if c == nil {
		return errors.New("relay: no client to set the bank's webhook with")
	}
	if ctx == nil {
		return nilctx.Err(ctx)
	}
	if r.Stopping() {
		return webhook.ErrShuttingDown
	}
	a := r.api
	// Reported once another call may run: OnError may make one.
	var reports []error
	defer func() { a.reportAll(reports) }()
	later := func(errs []error) { reports = append(reports, errs...) }
	// The bank has one webhook: another call reads it once this one has
	// set it, or undone its target.
	select {
	case a.adopting <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-a.adopting }()
	old, here, err := r.bankWebhook(ctx, c)
	if err != nil || here {
		return err
	}
	var added registration
	var before *registration
	if old != "" {
		added, before, err = a.addTargetThen(ctx, later, ownerAdopted, old, false, nil)
		if err != nil {
			return fmt.Errorf("relay: add the bank's webhook as a target: %w", err)
		}
	}
	tracked, call := notsent.Track(ctx)
	err = c.SetWebHook(tracked, a.ingress)
	if err == nil {
		return nil
	}
	why, notSent := call.NotSent(err)
	if !notSent && mayHaveBeenSet(tracked, call, err) {
		return notsent.Openf("relay: set the bank's webhook: the result is unknown, call AdoptExisting again: %w",
			&bankError{cause: err})
	}
	err = fmt.Errorf("relay: set the bank's webhook: %w", &bankError{cause: err, notSent: why})
	if old == "" {
		return err
	}

	return errors.Join(err, a.changeTargetsThen(context.WithoutCancel(ctx), later, func(gs []registration) ([]registration, error) {
		i := slices.IndexFunc(gs, func(g registration) bool {
			// Not one that somebody has changed since.
			return g.target == added.target && g.revision == added.revision
		})
		if i < 0 {
			return gs, nil
		}
		if before == nil {
			return slices.Delete(gs, i, i+1), nil
		}
		gs[i] = *before

		return gs, nil
	}))
}

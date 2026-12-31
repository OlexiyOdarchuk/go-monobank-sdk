package openbanking

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/answerheader"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errmessage"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/reqtext"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// ErrUnreadablePageLink is wrapped in the error of [Client.Transactions] for
// a page whose _links.next has an address without a pageId. The spec sends
// that link only when there is a next page, so the statement goes on and the
// SDK cannot follow it. A link without an address is no next page.
var ErrUnreadablePageLink = errors.New("openbanking: _links.next has no readable pageId, the statement goes on")

// ErrUnreadableRow is wrapped in the error that [Client.Accounts],
// [Client.Balances] and [Client.Transactions] return beside the result when a row
// of the list was left out of it: an account without resourceId, a balance without
// a readable balanceAmount, an entry of a statement that is not an object. There
// is a [monobank.RowError] for each row, but not for a balance inside an
// account of [Client.Accounts]. The text names the rows by their place in the
// answer, from 0, and never a value.
var ErrUnreadableRow = errors.New("openbanking: a row of the answer could not be read")

// AcceptedError is returned by [Client.CreateConsent],
// [Client.StartConsentAuthorisation], [Client.CreatePayment],
// [Client.StartPaymentAuthorisation] and [Client.RequestTestCertificate] when
// the bank answered 201 and the answer cannot be used: a field the spec
// requires is missing, the body is not the JSON of the spec or broke off, or it
// has an errCode, an errorCode or an errorDescription, whatever stands beside that.
// What the call creates may exist, so do not repeat the call.
//
// The method also returns its result, with the fields that could be read:
// the id is often there. The text of the error does not repeat the body.
//
// Check for this error first. Err can be a deadline or a broken connection,
// which [errors.Is] finds, and after most calls that is a reason to try
// again; here it is not. As a [net.Error] an AcceptedError is not a timeout.
// [monobank.MayHaveBeenDone] is true for it.
type AcceptedError struct {
	// Call is the name of the method, for example "CreateConsent".
	Call string
	// Body is the answer as far as it was received.
	Body []byte
	// Err says what is wrong with the answer. For a missing field and an
	// empty body it wraps [monobank.ErrEmptyResponse].
	Err error

	leavesOpen
}

// leavesOpen has [monobank.MayHaveBeenDone] say what the text of an
// [AcceptedError] says.
type leavesOpen = notsent.Open

// Error implements error.
func (e *AcceptedError) Error() string {
	return fmt.Sprintf("openbanking: %s: the bank accepted the request, do not repeat it: %v", e.Call, e.Err)
}

// Unwrap returns Err.
func (e *AcceptedError) Unwrap() error { return e.Err }

// Timeout reports false: [errors.As] with a [net.Error] stops here and does
// not reach a timeout in Err, after which callers repeat a request.
func (e *AcceptedError) Timeout() bool { return false }

// Temporary reports false, as [AcceptedError.Timeout] does.
func (e *AcceptedError) Temporary() bool { return false }

// LogValue implements [slog.LogValuer] with the text of the error, which
// leaves the body out.
func (e AcceptedError) LogValue() slog.Value { return slog.StringValue(e.Error()) }

// Format prints, for every verb, the text [AcceptedError.LogValue] gives slog.
func (e AcceptedError) Format(f fmt.State, verb rune) { redact.Format(f, verb, e.LogValue()) }

// noField reports a field the spec requires that a successful answer does not
// have, or has as null or blank.
func noField(name string) error { return nofield.Error("openbanking: the response has no " + name) }

// answer receives the body of an answer with the expected status. received
// is set once there is one, even if reading its body then fails:
// [monobank.Client.Do] copies only such a body, and [io.Copy] calls ReadFrom
// before the first read.
type answer struct {
	body     bytes.Buffer
	received bool
	header   http.Header
	seen     *undocopt.Answer
}

func (a *answer) ReadFrom(r io.Reader) (int64, error) {
	a.received = true

	return a.body.ReadFrom(r)
}

// Bytes lets [monobank.Client.Do] see a refusal in the answer.
func (a *answer) Bytes() []byte { return a.body.Bytes() }

func (a *answer) Write(p []byte) (int, error) { return a.body.Write(p) }

// Len and Truncate let [monobank.Client.Do] repeat a read whose answer broke
// off: the next attempt starts anew.
func (a *answer) Len() int { return a.body.Len() }

func (a *answer) Truncate(n int) {
	a.body.Truncate(n)
	a.received = false
}

// WholeAnswer tells it that no other answer is needed.
func (a *answer) WholeAnswer() bool { return jsonfield.Whole(jsonfield.WithoutMark(a.body.Bytes())) }

// watch has a keep what [undocopt.Answer] needs of the answer to req.
func (a *answer) watch(req *http.Request) {
	var ctx context.Context
	ctx, a.seen = undocopt.Watch(req.Context())
	*req = *req.WithContext(ctx)
}

// do sends req and has the error of another status take its code and text
// from the bank's first message.
func (c *Client) do(req *http.Request, v any, expected int) error {
	if err := reqtext.URL(req.URL, "openbanking", ErrInvalidRequest); err != nil {
		return err
	}
	*req = *req.WithContext(errmessage.With(errcode.Strict(req.Context()), firstMessage))

	return c.c.Do(req, v, expected)
}

// read sends a request for data and returns the answer, which has to have
// the required fields. Only an [incomplete] answer comes beside an error.
func read[T any](c *Client, req *http.Request, required ...string) (*T, error) {
	var (
		a   answer
		out T
	)
	a.watch(req)
	defer a.seen.Done()
	sendErr := c.do(req, &a, http.StatusOK)
	if !a.received {
		return nil, sendErr
	}
	if err := a.decode(sendErr, &out, required); err != nil {
		return nil, err
	}
	if r, ok := any(&out).(incomplete); ok {
		if err := r.lacks(); err != nil {
			return &out, a.seen.Rows(err)
		}
	}

	return &out, nil
}

// incomplete is an answer that can be decoded and still lack something. The
// error, the one of the call, says where as an [undoc.FieldError].
type incomplete interface{ lacks() error }

var _ = []incomplete{
	(*accountsWire)(nil), (*balancesWire)(nil), (*statementWire)(nil), (*startAuthorisationWire)(nil), (*CertificateStatusResponse)(nil),
}

// wire is a private type that reads the answer of an exported one. The reports
// of undocumented behaviour are about the exported one.
type wire interface{ model() any }

func modelOf(out any) any {
	if w, ok := out.(wire); ok {
		return w.model()
	}

	return out
}

// withHeaders is a result that has headers of the answer beside its body.
type withHeaders interface{ setHeaders(h http.Header) }

func (r *CreateConsentResponse) setHeaders(h http.Header) { r.Location = h.Get(HeaderLocation) }

func (r *CreatePaymentResponse) setHeaders(h http.Header) {
	r.SCAApproach = SCAApproach(h.Get(HeaderASPSPSCAApproach))
}

func (r *StartAuthorisationResponse) setHeaders(h http.Header) {
	r.SCAApproach, r.Location = SCAApproach(h.Get(HeaderASPSPSCAApproach)), h.Get(HeaderLocation)
}

// create sends a request that creates or starts something. When the bank
// accepted it and the answer is not usable, the error is an
// [AcceptedError] and the result has what could be read.
func create[T any](c *Client, req *http.Request, call string, required ...string) (*T, error) {
	var (
		a   answer
		out T
	)
	a.watch(req)
	defer a.seen.Done()
	*req = *req.WithContext(answerheader.Capture(req.Context(), &a.header))
	sendErr := c.do(req, &a, http.StatusCreated)
	var refused *monobank.APIError
	inAnswer := errors.As(sendErr, &refused) && refused.StatusCode == http.StatusCreated
	if !a.received && !inAnswer {
		return nil, sendErr
	}
	if r, ok := any(&out).(withHeaders); ok {
		r.setHeaders(a.header)
	}
	if inAnswer { // it says of an error; what stands beside it is not lost
		lenient.Fill(jsonfield.WithoutMark(refused.Body), &out)

		return &out, &AcceptedError{Call: call, Body: refused.Body, Err: refused}
	}
	if err := a.decode(sendErr, &out, required); err != nil {
		return &out, &AcceptedError{Call: call, Body: a.body.Bytes(), Err: err}
	}
	if r, ok := any(&out).(incomplete); ok {
		if err := r.lacks(); err != nil {
			return &out, &AcceptedError{Call: call, Body: a.body.Bytes(), Err: a.seen.Rows(err)}
		}
	}

	return &out, nil
}

// errEmptyBody is the error of an answer that was read and has no value.
var errEmptyBody = fmt.Errorf("decode response: %w", monobank.ErrEmptyResponse)

// decode reads the JSON of the answer into out and checks the required
// fields. readErr is the error of reading the body; it does not matter when
// what came is complete. After an error out has the fields that could be
// read.
func (a *answer) decode(readErr error, out any, required []string) error {
	var value json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(jsonfield.WithoutMark(a.body.Bytes()))).Decode(&value); err != nil {
		switch {
		case readErr != nil:
			return readErr
		case errors.Is(err, io.EOF):
			return errEmptyBody
		default:
			a.seen.Decoded(modelOf(out), nil, err)
		}

		return fmt.Errorf("decode response: %w", jsonfield.NotJSON(err))
	}
	err := lenient.Unmarshal(value, out)
	a.seen.Decoded(modelOf(out), value, err)
	if err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := jsonfield.Unmarshal(value, &fields); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	for _, name := range required {
		if !hasField(fields, name) {
			return a.seen.Missing(name, noField(name))
		}
	}

	return nil
}

// hasField reports whether the object has the field with a value that is
// neither null nor a blank string. Names match in any case, as they do when
// encoding/json fills a struct.
func hasField(fields map[string]json.RawMessage, name string) bool {
	for key, value := range fields {
		// null leaves s empty.
		var s string
		if strings.EqualFold(key, name) && (json.Unmarshal(value, &s) != nil || !isBlank(s)) {
			return true
		}
	}

	return false
}

// firstMessage is the [errmessage.Reader] of this API: the first of the
// messages [Messages] returns.
func firstMessage(body []byte) (code, text string) {
	if msgs := messagesIn(body); len(msgs) > 0 {
		return msgs[0].Code, msgs[0].Text
	}

	return "", ""
}

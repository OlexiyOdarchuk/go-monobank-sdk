package openbanking

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/answerheader"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errmessage"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// ErrUnreadablePageLink is wrapped in the error of [Client.Transactions] for
// a page whose _links.next has an address without a pageId. The spec sends
// that link only when there is a next page, so the statement goes on and the
// SDK cannot follow it. A link without an address is no next page.
var ErrUnreadablePageLink = errors.New("openbanking: _links.next has no readable pageId, the statement goes on")

// AcceptedError is returned by [Client.CreateConsent],
// [Client.StartConsentAuthorisation], [Client.CreatePayment],
// [Client.StartPaymentAuthorisation] and [Client.RequestTestCertificate] when
// the bank answered 201 and the answer cannot be used: a field the spec
// requires is missing, or the body is not the JSON of the spec or broke off.
// What the call creates may exist, so do not repeat the call.
//
// The method also returns its result, with the fields that could be read:
// the id is often there. The text of the error does not repeat the body.
//
// Check for this error first. Err can be a deadline or a broken connection,
// which [errors.Is] finds, and after most calls that is a reason to try
// again; here it is not. As a [net.Error] an AcceptedError is not a timeout.
type AcceptedError struct {
	// Call is the name of the method, for example "CreateConsent".
	Call string
	// Body is the answer as far as it was received.
	Body []byte
	// Err says what is wrong with the answer. For a missing field and an
	// empty body it wraps [monobank.ErrEmptyResponse].
	Err error
}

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

// errNotOfTheSpec stands for an error whose text is not known to be free of
// the bank's values.
var errNotOfTheSpec = errors.New("the answer does not have the form of the spec")

// noFieldError reports a field the spec requires that a successful answer
// does not have, or has as null or blank. It wraps
// [monobank.ErrEmptyResponse] with a message of its own, because the answer
// may have a body.
type noFieldError string

func (field noFieldError) Error() string { return "openbanking: the response has no " + string(field) }

func (noFieldError) Unwrap() error { return monobank.ErrEmptyResponse }

// answer receives the body of an answer with the expected status. received
// is set once there is one, even if reading its body then fails:
// [monobank.Client.Do] copies only such a body, and [io.Copy] calls ReadFrom
// before the first read.
type answer struct {
	body     bytes.Buffer
	received bool
	header   http.Header
}

func (a *answer) ReadFrom(r io.Reader) (int64, error) {
	a.received = true

	return a.body.ReadFrom(r)
}

func (a *answer) Write(p []byte) (int, error) { return a.body.Write(p) }

// do sends req and has the error of another status take its code and text
// from the bank's first message.
func (c *Client) do(req *http.Request, v any, expected int) error {
	*req = *req.WithContext(errmessage.With(req.Context(), firstMessage))

	return c.c.Do(req, v, expected)
}

// read sends a request for data and returns the answer, which has to have
// the required fields.
func read[T any](c *Client, req *http.Request, required ...string) (*T, error) {
	var (
		a   answer
		out T
	)
	sendErr := c.do(req, &a, http.StatusOK)
	if !a.received {
		return nil, sendErr
	}
	if err := a.decode(sendErr, &out, required); err != nil {
		return nil, err
	}

	return &out, nil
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
	*req = *req.WithContext(answerheader.Capture(req.Context(), &a.header))
	sendErr := c.do(req, &a, http.StatusCreated)
	if !a.received {
		return nil, sendErr
	}
	if r, ok := any(&out).(withHeaders); ok {
		r.setHeaders(a.header)
	}
	if err := a.decode(sendErr, &out, required); err != nil {
		return &out, &AcceptedError{Call: call, Body: a.body.Bytes(), Err: err}
	}

	return &out, nil
}

// decode reads the JSON of the answer into out and checks the required
// fields. readErr is the error of reading the body; it does not matter when
// what came is complete. After an error out has the fields that could be
// read.
func (a *answer) decode(readErr error, out any, required []string) error {
	var value json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(a.body.Bytes())).Decode(&value); err != nil {
		switch {
		case readErr != nil:
			return readErr
		case errors.Is(err, io.EOF):
			err = monobank.ErrEmptyResponse
		}

		return fmt.Errorf("decode response: %w", err)
	}
	if err := json.Unmarshal(value, out); err != nil {
		err = withoutValue(err)
		var odd *json.UnmarshalTypeError
		if errors.As(err, &odd) && odd.Field == "" {
			t := reflect.TypeOf(out).Elem()
			odd.Struct, odd.Field = t.Name(), oddField(value, t)
		}

		return fmt.Errorf("decode response: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return fmt.Errorf("decode response: %w", withoutValue(err))
	}
	for _, name := range required {
		if !hasField(fields, name) {
			return noFieldError(name)
		}
	}

	return nil
}

// withoutValue returns the error of encoding/json for a value of another type
// without the value: the original quotes a number that does not fit. The name
// of the field stays.
func withoutValue(err error) error {
	var odd *json.UnmarshalTypeError
	if !errors.As(err, &odd) {
		return errNotOfTheSpec
	}
	kind, _, _ := strings.Cut(odd.Value, " ")

	return &json.UnmarshalTypeError{
		Value: kind, Type: odd.Type, Offset: odd.Offset, Struct: odd.Struct, Field: odd.Field,
	}
}

// oddField returns the path of the first field of t that the object does not
// decode into, or "". Since Go 1.27 encoding/json does not name the field when
// the error is from an UnmarshalJSON method, as that of [Date].
func oddField(object json.RawMessage, t reflect.Type) string {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	var values map[string]json.RawMessage
	if t.Kind() != reflect.Struct || json.Unmarshal(object, &values) != nil {
		return ""
	}
	for field := range t.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		value, ok := values[name]
		if !ok || json.Unmarshal(value, reflect.New(field.Type).Interface()) == nil {
			continue
		}
		if inner := oddField(value, field.Type); inner != "" {
			return name + "." + inner
		}

		return name
	}

	return ""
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

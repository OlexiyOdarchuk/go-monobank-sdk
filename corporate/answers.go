package corporate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/errcode"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
)

// requireField returns an error when a field that the spec requires is
// missing from the 200 that the call with ctx kept, or blank.
func requireField(ctx context.Context, field, value string) error {
	if strings.TrimSpace(value) == "" {
		return errcode.Named(ctx, nofield.Error("corporate: the response has no "+field))
	}

	return nil
}

// mayExist wraps the reason why the answer to a create request, accepted
// with 200, does not give what was asked for.
func mayExist(what string, err error) error {
	return fmt.Errorf("corporate: %s may have been created: %w", what, err)
}

// create sends req, which makes what, and decodes the answer into out.
func (c *Client) create(req *http.Request, a auth.Authorizer, what string, out any) error {
	var answer createAnswer
	if err := c.do(req, a, &answer, http.StatusOK); err != nil {
		switch {
		case !answer.received:
			return err
		case !jsonfield.Whole(answer.body.Bytes()): // whole JSON is enough
			return mayExist(what, err)
		}
	}
	if len(bytes.TrimSpace(answer.body.Bytes())) == 0 {
		return mayExist(what, monobank.ErrEmptyResponse)
	}
	if err := jsonfield.Unmarshal(answer.body.Bytes(), out); err != nil {
		return mayExist(what, errcode.In(answer.body.Bytes(), fmt.Errorf("decode response: %w", err)))
	}

	return nil
}

// createAnswer receives the body of a create response. received is set once
// the bank has answered 200, even if reading the body then fails:
// [monobank.Client.Do] copies only the body of an expected status, and
// [io.Copy] calls ReadFrom before the first read.
type createAnswer struct {
	body     bytes.Buffer
	received bool
}

func (a *createAnswer) ReadFrom(r io.Reader) (int64, error) {
	a.received = true

	return a.body.ReadFrom(r)
}

// Bytes, Len and Truncate let [monobank.Client.Do] see a refusal in the answer
// and take it back; the error is then its own.
func (a *createAnswer) Bytes() []byte { return a.body.Bytes() }

func (a *createAnswer) Len() int { return a.body.Len() }

func (a *createAnswer) Truncate(n int) {
	a.body.Truncate(n)
	a.received = false
}

func (a *createAnswer) Write(p []byte) (int, error) {
	a.received = true

	return a.body.Write(p)
}

// textOrNumber is text that the bank may also send as a JSON number, which
// is kept as written. Unlike lenient.Text it refuses other types: a value
// lost from identity data must not look like an empty one.
type textOrNumber string

// UnmarshalJSON decodes either form; null leaves the value as it is.
func (t *textOrNumber) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] >= '0' && data[0] <= '9' {
		*t = textOrNumber(data)

		return nil
	}

	return json.Unmarshal(data, (*string)(t))
}

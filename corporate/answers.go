package corporate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
)

// missingField reports a field that the spec requires and a 200 lacks, or
// has blank. It wraps [monobank.ErrEmptyResponse] without repeating its text,
// because the response may have a body.
type missingField string

func (f missingField) Error() string { return "corporate: the response has no " + string(f) }

func (missingField) Unwrap() error { return monobank.ErrEmptyResponse }

// requireField returns an error when the value of a required field is blank.
func requireField(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return missingField(field)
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
		if answer.received {
			return mayExist(what, err)
		}

		return err
	}
	if len(bytes.TrimSpace(answer.body.Bytes())) == 0 {
		return mayExist(what, monobank.ErrEmptyResponse)
	}
	if err := json.Unmarshal(answer.body.Bytes(), out); err != nil {
		return mayExist(what, fmt.Errorf("decode response: %w", err))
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

func (a *createAnswer) Write(p []byte) (int, error) {
	a.received = true

	return a.body.Write(p)
}

// textOrNumber is text that the bank may also send as a JSON number, which
// is kept as written.
type textOrNumber string

// UnmarshalJSON decodes either form; null leaves the value as it is.
func (t *textOrNumber) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] >= '0' && data[0] <= '9' {
		*t = textOrNumber(data)

		return nil
	}

	return json.Unmarshal(data, (*string)(t))
}

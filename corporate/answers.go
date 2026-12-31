package corporate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/auth"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/nofield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// requireField returns an error when a field that the spec requires is
// missing from a 200 or blank. field may have positions in a list.
func requireField(seen *undocopt.Answer, field, value string) error {
	if strings.TrimSpace(value) == "" {
		return seen.Missing(listIndex.ReplaceAllString(field, "[]"),
			nofield.Error("corporate: the response has no "+field))
	}

	return nil
}

var listIndex = regexp.MustCompile(`\[\d+\]`)

// mayExist wraps the reason why the answer to a create request, accepted
// with 200, does not give what was asked for.
func mayExist(what string, err error) error {
	return notsent.Openf("corporate: %s may have been created: %w", what, err)
}

// create sends req, which makes what, and decodes the answer into out. seen
// is the answer it gets.
func (c *Client) create(req *http.Request, a auth.Authorizer, what string, out any) (seen *undocopt.Answer, err error) {
	ctx, seen := undocopt.Watch(req.Context())
	*req = *req.WithContext(ctx)
	var answer createAnswer
	if err := c.do(req, a, &answer, http.StatusOK); err != nil {
		switch {
		case !answer.received:
			return nil, err
		case !jsonfield.Whole(jsonfield.WithoutMark(answer.body.Bytes())): // whole JSON is enough
			return nil, mayExist(what, err)
		}
	}
	body := jsonfield.WithoutMark(answer.body.Bytes())
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, mayExist(what, monobank.ErrEmptyResponse)
	}
	err = lenient.Unmarshal(body, out)
	seen.Decoded(out, body, err)
	if err != nil {
		return nil, mayExist(what, fmt.Errorf("decode response: %w", err))
	}

	return seen, nil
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

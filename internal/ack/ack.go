// Package ack reads the answer to a write from which the caller needs nothing:
// the bank's "done" is a success status and either no body or JSON. Another
// body, such as the page of a proxy, does not say that the bank got the
// request.
package ack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

var errNotJSON = errors.New("the answer is neither empty nor JSON, so it may not be the bank's; the operation may have been done")

// Do calls send with where the body of an answer with an expected status goes,
// and returns the error of the call. An answer with an error of the bank is
// one of send.
func Do(send func(body any) error) error {
	var got answer
	err := send(&got)
	switch {
	case err != nil && !got.received:
		return err
	case err != nil:
		if jsonfield.Whole(got.body.Bytes()) { // whole JSON is enough
			return nil
		}

		return fmt.Errorf("%w; the operation may have been done", err)
	}
	if body := bytes.TrimSpace(got.body.Bytes()); len(body) > 0 && !json.Valid(body) {
		return errNotJSON
	}

	return nil
}

// answer is the body of an answer. received is set once the bank has answered
// with an expected status, also if reading the body then fails: io.Copy calls
// ReadFrom before the first read.
type answer struct {
	body     bytes.Buffer
	received bool
}

func (a *answer) ReadFrom(r io.Reader) (int64, error) {
	a.received = true

	return a.body.ReadFrom(r)
}

func (a *answer) Write(p []byte) (int, error) {
	a.received = true

	return a.body.Write(p)
}

// Bytes, Len and Truncate let [monobank.Client.Do] see an error of the bank in
// the answer and take the answer back; the error is then its own.
//
// [monobank.Client.Do]: https://pkg.go.dev/github.com/OlexiyOdarchuk/go-monobank-sdk/v2#Client.Do
func (a *answer) Bytes() []byte { return a.body.Bytes() }

func (a *answer) Len() int { return a.body.Len() }

func (a *answer) Truncate(n int) {
	a.body.Truncate(n)
	a.received = false
}

// WholeAnswer tells it that no other answer is needed.
func (a *answer) WholeAnswer() bool { return jsonfield.Whole(a.body.Bytes()) }

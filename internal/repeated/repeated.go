// Package repeated reads a 4xx to a request that removes something and that
// the client has repeated: an earlier attempt may have removed it, and only its
// answer was lost. The rules are those of monobank-rs (decision of 2026-12-30).
package repeated

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lostanswer"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/notsent"
)

// Outcome is what the error of a call means for the change it asked for.
type Outcome int

const (
	// Plain is an error that means what it says, or none.
	Plain Outcome = iota
	// Gone is a 404 of the API after an attempt that may have been carried out:
	// there is nothing left to remove.
	Gone
	// Unknown is another 4xx after such an attempt, or a 404 that may not be of
	// the API: its body is neither empty nor a JSON object, or broke off.
	Unknown
)

// Send sends req with do and says what its error means. An attempt that was
// refused, with 429 too, or had no connection was not carried out; one that got
// no answer may have been, and req is repeated after it too.
func Send(req *http.Request, do func(*http.Request) error) (Outcome, error) {
	ctx, call := notsent.Track(req.Context())
	req = req.WithContext(ctx)
	lostanswer.Mark(req)
	err := do(req)
	var answer *monobank.APIError
	if !errors.As(err, &answer) || answer.StatusCode < 400 || answer.StatusCode > 499 || !call.EarlierMayBeDone() {
		return Plain, err
	}
	if noneLeft(call, err) {
		return Gone, err
	}

	return Unknown, err
}

// Read makes a call that reads the state back, and says whether its error is
// a 404 of the API too.
func Read(ctx context.Context, do func(context.Context) error) (gone bool, err error) {
	ctx, call := notsent.Track(ctx)
	err = do(ctx)

	return noneLeft(call, err), err
}

// noneLeft reports whether err, of call, is a 404 of the API and not of
// something in front of it, by its body: a whole one that is empty or a JSON
// object.
func noneLeft(call *notsent.Tracker, err error) bool {
	var answer *monobank.APIError
	if !errors.As(err, &answer) || answer.StatusCode != http.StatusNotFound || call.ErrorBodyCut() {
		return false
	}
	body := bytes.TrimSpace(jsonfield.WithoutMark(answer.Body))

	return len(body) == 0 || body[0] == '{' && json.Valid(body)
}

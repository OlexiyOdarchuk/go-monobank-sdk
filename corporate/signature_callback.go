package corporate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/bodyread"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
)

// SignatureCallbackOptions configures [NewSignatureCallbackHandler].
type SignatureCallbackOptions struct {
	// OnRequestID is required. It receives only the untrusted requestId.
	// Ignore IDs you did not get from [Client.SignatureCreate]. For known
	// IDs confirm the state through [Client.SignatureStatus] before acting.
	// Limit repeated lookups. An error makes the handler answer 500.
	OnRequestID func(ctx context.Context, requestID string) error

	// BodyTimeout bounds the reading of the whole body; 0 means 10 s. When
	// it ends first the answer is 408. A negative value means no limit of
	// the handler's own. A positive server ReadTimeout no longer than this
	// limit is kept. Otherwise the handler sets a fresh deadline when
	// reading starts; a deadline set by middleware is replaced. Set
	// ReadHeaderTimeout and ReadTimeout on the server too: only the latter
	// bounds the body behind a ResponseWriter that has neither
	// SetReadDeadline nor Unwrap() http.ResponseWriter.
	BodyTimeout time.Duration

	// OnError is optional. It receives every refused POST and the errors
	// of OnRequestID. The handler's own errors never include the body.
	OnError func(err error)
}

// NewSignatureCallbackHandler serves POSTs to [SignatureCreateRequest.CallbackURL].
// Mount it separately from [BankRequestHandler]. Anyone can send a callback.
// This handler does not authenticate the sender, even when X-Sign is present.
//
// A nil [SignatureCallbackOptions.OnRequestID] is a configuration error. The
// handler answers 200 on success, 500 on callback error, 405 for other
// methods, 413 above 1 MiB, 408 for a body not read within
// [SignatureCallbackOptions.BodyTimeout], and 400 for another read error,
// unreadable JSON or a missing, repeated, non-string or blank requestId.
func NewSignatureCallbackHandler(opts SignatureCallbackOptions) (http.Handler, error) {
	if opts.OnRequestID == nil {
		return nil, errors.New("corporate: SignatureCallbackOptions.OnRequestID is required")
	}
	report := func(err error) {
		if opts.OnError != nil {
			opts.OnError(err)
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := bodyread.Read(w, r, DefaultBankRequestMaxBodyBytes, opts.BodyTimeout)
		if err != nil {
			report(fmt.Errorf("corporate: rejected signature callback: read body: %w", err))
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
			} else {
				w.WriteHeader(bodyread.Status(err))
			}
			return
		}
		// The documents are untrusted and may change shape. Read only the
		// exact key and refuse ambiguous IDs, including escaped duplicates.
		root, ok := eventjson.Read(body)
		id, _ := eventjson.Once(root, "requestId").(string)
		if !ok || strings.TrimSpace(id) == "" {
			report(errors.New("corporate: rejected signature callback: no single requestId in a JSON object"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := opts.OnRequestID(r.Context(), id); err != nil {
			report(fmt.Errorf("corporate: signature callback: %w", err))
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}), nil
}

package corporate

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/eventjson"
)

// NewSignatureCallbackHandler serves POSTs to [SignatureCreateRequest.CallbackURL].
// Mount it separately from [BankRequestHandler]. Anyone can send a callback.
// This handler does not authenticate the sender, even when X-Sign is present.
//
// onRequestID receives only the untrusted requestId. Ignore IDs you did not
// get from [Client.SignatureCreate]. For known IDs confirm the state through
// [Client.SignatureStatus] before acting. Limit repeated lookups.
//
// A nil callback is a configuration error. The handler answers 200 on success,
// 500 on callback error, 405 for other methods, 413 above 1 MiB, and 400 for
// unreadable JSON or a missing, repeated, non-string or blank requestId.
func NewSignatureCallbackHandler(onRequestID func(context.Context, string) error) (http.Handler, error) {
	if onRequestID == nil {
		return nil, errors.New("corporate: a signature callback requires onRequestID")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, DefaultBankRequestMaxBodyBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
			} else {
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		// The documents are untrusted and may change shape. Read only the
		// exact key and refuse ambiguous IDs, including escaped duplicates.
		root, ok := eventjson.Read(body)
		id, _ := eventjson.Once(root, "requestId").(string)
		if !ok || strings.TrimSpace(id) == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if err := onRequestID(r.Context(), id); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}), nil
}

package jar

import (
	"fmt"
	"net/http"
)

// notFoundOr returns e, wrapped with [ErrNotFound] when it is one of
// the answers the endpoints give for a jar that does not exist. Seen
// on the live API on 2026-12-17: api.monobank.ua answers 400
// {"errCode":"DEFAULT_ERROR","errText":"invalid alias"}, and
// send.monobank.ua answers 200 {"errCode":"7014", ...}. Other 400s and
// codes stay plain [*APIError]s: DEFAULT_ERROR alone says nothing.
func notFoundOr(e *APIError) error {
	notFound := (e.StatusCode == http.StatusBadRequest && e.ErrCode == "DEFAULT_ERROR" && e.ErrText == "invalid alias") ||
		(e.StatusCode == http.StatusOK && e.ErrCode == "7014")
	if notFound {
		return fmt.Errorf("%w: %w", ErrNotFound, e)
	}

	return e
}

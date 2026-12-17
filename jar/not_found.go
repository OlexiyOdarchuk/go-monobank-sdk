package jar

import (
	"fmt"
	"net/http"
)

// notFoundOr returns e, wrapped with [ErrNotFound] when it is the
// answer api.monobank.ua gives for a jar that does not exist, seen on
// the live API on 2026-12-17: 400
// {"errCode":"DEFAULT_ERROR","errText":"invalid alias"}. Other 400s
// stay plain [*APIError]s: DEFAULT_ERROR alone says nothing.
//
// send.monobank.ua answers a missing short id with a 200 and errCode
// 7014, but its text is the bank's generic "try again later". Reporting
// a temporary failure as a missing jar could make an app drop a real
// one, so 7014 stays a plain *APIError.
func notFoundOr(e *APIError) error {
	if e.StatusCode == http.StatusBadRequest && e.ErrCode == "DEFAULT_ERROR" && e.ErrText == "invalid alias" {
		return fmt.Errorf("%w: %w", ErrNotFound, e)
	}

	return e
}

package jar

import "net/http"

// errCodeRateLimited is the errCode of the bank's "too many requests"
// answer, the same code as in acquiring. The jar endpoints are
// undocumented, so their use of it is known from the bank's answers:
// /bank/jar answered a 429 with it on 2026-12-16, and an answer with a
// 200 and this code has been seen as well.
const errCodeRateLimited = "TMR"

// isRateLimited reports whether e is a "too many requests" answer: any
// 429, or errCode TMR with whatever status. The 429 alone also covers a
// proxy in front of the endpoints, which sends no errCode. The code
// counts at any status, as in acquiring.IsTooManyRequests, because here it
// comes with a 200 too; monobank.ErrTooManyRequests goes by the status
// alone. Anything else, such as an errorDescription with a 200, stays a
// plain [*APIError].
func isRateLimited(e *APIError) bool {
	return e.StatusCode == http.StatusTooManyRequests || e.ErrCode == errCodeRateLimited
}

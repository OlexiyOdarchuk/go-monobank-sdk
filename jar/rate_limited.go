package jar

// errCodeRateLimited is the errCode with which the jar endpoints answer
// a request over their limit, the same code as in acquiring. The
// endpoints are undocumented, so it is known from the bank's answers:
// they send it with a 200.
const errCodeRateLimited = "TMR"

// isRateLimited reports whether e is the bank's "too many requests"
// answer. The errCode alone decides, not the HTTP status: the status
// has been 200 so far, and the code says nothing else. An answer that
// only reads like one (a 429 with no errCode, an errorDescription)
// stays a plain [*APIError].
func isRateLimited(e *APIError) bool {
	return e.ErrCode == errCodeRateLimited
}

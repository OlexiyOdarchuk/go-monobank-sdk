// Package relaycode knows the errors of the webhook relay protocol relay/1.
// Package webhook/relay answers with them, and the reports of undocumented
// behaviour pass over them.
package relaycode

import (
	"encoding/json"
	"slices"
)

// All are the values of errCode in the package documentation of webhook/relay,
// where a test compares the two and the code.
var All = []string{
	"BAD_REQUEST",
	"BAD_FILTER",
	"UNAUTHORIZED",
	"FORBIDDEN",
	"OUT_OF_SCOPE",
	"NOT_FOUND",
	"METHOD_NOT_ALLOWED",
	"KEY_FULL",
	"PULL_IN_PROGRESS",
	"TOO_MANY_KEYS",
	"TOO_MANY_TARGETS",
	"TARGET_CHECK_FAILED",
	"TARGET_ADDRESS_FORBIDDEN",
	"RATE_LIMITED",
	"INTERNAL_ERROR",
	"BANK_UNAVAILABLE",
	"SHUTTING_DOWN",
}

// Error reports whether body is an error of a relay: a JSON object whose
// errCode is one of [All].
func Error(body []byte) bool {
	var fields map[string]json.RawMessage // the exact names
	var code string

	return json.Unmarshal(body, &fields) == nil && json.Unmarshal(fields["errCode"], &code) == nil &&
		slices.Contains(All, code)
}

// Package relaycode knows the errors of the webhook relay protocol relay/1.
// Package webhook/relay answers with them, and the reports of undocumented
// behaviour pass over them.
package relaycode

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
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
// one errCode is one of [All]. A relay never sends that field twice.
func Error(body []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') || !json.Valid(body) {
		return false
	}
	known, codes := false, 0
	for dec.More() {
		key, _ := dec.Token() // the body is valid
		name, _ := key.(string)
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return false
		}
		if strings.EqualFold(name, "errCode") {
			codes++
			var code string
			known = name == "errCode" && json.Unmarshal(value, &code) == nil && slices.Contains(All, code)
		}
	}

	return known && codes == 1
}

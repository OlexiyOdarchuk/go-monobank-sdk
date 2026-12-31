package business

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The view tells which of the deduper options is set, and no other.
func TestWebhookHandlerOptions_LogValueShowsTheDeduper(t *testing.T) {
	type claims struct{ ClaimDeduper }
	type contexts struct{ ContextDeduper }
	options := map[string]WebhookHandlerOptions{
		"dedupSet":        {Dedup: NewMemoryDeduper(1)},
		"dedupContextSet": {DedupContext: contexts{}},
		"dedupClaimSet":   {DedupClaim: claims{}},
		"dedupTokenSet":   {DedupToken: NewMemoryDeduper(1)},
		"none":            {},
	}
	for set, o := range options {
		shown := map[string]bool{}
		for _, a := range o.LogValue().Group() {
			shown[a.Key] = a.Value.String() == "true"
		}
		for name := range options {
			assert.Equal(t, name == set && name != "none", shown[name], "%s with %s", name, set)
		}
	}
}

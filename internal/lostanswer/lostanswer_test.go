package lostanswer

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Another request that takes over the context, one a hook makes for example,
// is not marked.
func TestMark_isOfOneRequest(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, "https://bank.example/x", http.NoBody)
	require.NoError(t, err)
	assert.False(t, MayRepeat(req))
	Mark(req)
	assert.True(t, MayRepeat(req))

	other, err := http.NewRequestWithContext(req.Context(), http.MethodDelete, "https://bank.example/y", http.NoBody)
	require.NoError(t, err)
	assert.False(t, MayRepeat(other))
}

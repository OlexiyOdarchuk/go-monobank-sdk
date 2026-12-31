package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errDial = errors.New("dialed")

// Limit keeps the way a transport dials, whichever of its fields says it.
func TestLimit_keepsTheDialer(t *testing.T) {
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		_, ok := ctx.Deadline()
		assert.True(t, ok)

		return nil, errDial
	}
	_, err := Limit(&http.Transport{DialContext: dial}).DialContext(t.Context(), "tcp", "bank.example:443")
	require.ErrorIs(t, err, errDial)

	old := Limit(&http.Transport{Dial: func(string, string) (net.Conn, error) { return nil, errDial }}) //nolint:staticcheck // the case under test
	assert.Nil(t, old.DialContext)
	_, err = old.Dial("tcp", "bank.example:443") //nolint:staticcheck // as above
	require.ErrorIs(t, err, errDial)

	assert.NotNil(t, Limit(&http.Transport{}).DialContext)
}

// All clients share one transport, so they share its connections, and
// http.DefaultTransport itself is not changed.
func TestDefault(t *testing.T) {
	s := &shared{}
	def, ok := http.DefaultTransport.(*http.Transport)
	require.True(t, ok)
	own := s.current()
	assert.Same(t, own, s.current())
	assert.NotSame(t, def, own)
	s.CloseIdleConnections()

	http.DefaultTransport = def.Clone()
	defer func() { http.DefaultTransport = def }()
	assert.NotSame(t, own, s.current())
}

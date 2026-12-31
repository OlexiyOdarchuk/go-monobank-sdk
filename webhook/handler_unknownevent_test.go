package webhook

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandler_OnUnknownEvent(t *testing.T) {
	g := &received{fail: errors.New("store down")}
	down := g.fail
	post := g.overHTTP(t, Options{OnUnknownEvent: g.onUnknown})
	assert.Equal(t, http.StatusInternalServerError, post(futureEvent), "a failure brings the event back")
	require.Len(t, g.errs, 1)
	require.ErrorIs(t, g.errs[0], down)

	g.fail = nil
	assert.Equal(t, http.StatusOK, post(futureEvent))
	assert.Equal(t, http.StatusOK, post(futureEvent), "a repeat is answered from the deduper")
	assert.Equal(t, []string{futureEvent, futureEvent}, g.unknown)

}

// It runs only for a body whose signature verified.
func TestHandler_OnUnknownEventAfterTheSignature(t *testing.T) {
	h := newRelayHandler(t, Options{OnUnknownEvent: func(context.Context, []byte) error {
		t.Error("OnUnknownEvent called")

		return nil
	}})
	srv := httptest.NewServer(h)
	defer srv.Close()
	for name, sign := range map[string]string{
		"missing":                 "",
		"wrong":                   signWith(t, otherPrivKey(), futureEvent)[:44] + signWith(t, otherPrivKey(), "x")[44:],
		"of another key":          signWith(t, strangerKey(), futureEvent),
		"valid over another body": signWith(t, otherPrivKey(), futureEvent+" "),
	} {
		assert.Equal(t, http.StatusUnauthorized, sendHTTP(t, srv.URL, futureEvent, sign, "k1"), name)
	}
}

func TestNewHandler_unknownTypeConflict(t *testing.T) {
	_, err := NewHandler(context.Background(), Options{
		Keys:           relayKeys(),
		OnEvent:        nopOnEvent,
		OnUnknownEvent: func(context.Context, []byte) error { return nil },
		OnUnknownType:  func(context.Context, []byte) {},
	})
	require.ErrorIs(t, err, ErrUnknownTypeConflict)
}

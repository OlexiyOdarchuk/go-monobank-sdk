package acquiring

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWebhookHandler_MaxAge(t *testing.T) {
	dated := func(modified string) string {
		return `{"invoiceId":"p2_x","status":"success","amount":4200,"ccy":980` + modified + `}`
	}
	at := func(age time.Duration) string {
		return `,"modifiedDate":"` + time.Now().Add(-age).UTC().Format(time.RFC3339Nano) + `"`
	}
	for name, tc := range map[string]struct {
		modified string
		want     error
		runs     int
	}{
		"fresh":        {at(time.Minute), nil, 1},
		"stale":        {at(2 * time.Hour), ErrWebhookStale, 0},
		"no date":      {"", ErrWebhookNoTimestamp, 1},
		"null date":    {`,"modifiedDate":null`, ErrWebhookNoTimestamp, 1},
		"year 1":       {`,"modifiedDate":"0001-01-01T00:00:00Z"`, ErrWebhookNoTimestamp, 1},
		"another form": {`,"modifiedDate":"SECRET"`, ErrWebhookNoTimestamp, 1},
	} {
		t.Run(name, func(t *testing.T) {
			s := newHookServer(t, WebhookHandlerOptions{MaxAge: time.Hour})
			assert.Equal(t, http.StatusOK, s.post(dated(tc.modified)))
			assert.Len(t, s.seen, tc.runs)
			if tc.want == nil {
				assert.Empty(t, s.errs)

				return
			}
			require.Len(t, s.errs, 1)
			require.ErrorIs(t, s.errs[0], tc.want)
			assert.NotContains(t, s.errs[0].Error(), "SECRET")
		})
	}

	t.Run("a stale event that cannot be read", func(t *testing.T) {
		s := newHookServer(t, WebhookHandlerOptions{MaxAge: time.Hour, OnUnparsed: func(context.Context, *UnparsedWebhook) error {
			t.Error("OnUnparsed called")

			return nil
		}})
		assert.Equal(t, http.StatusOK, s.post(`{"invoiceId":"p2_x"`+at(2*time.Hour)+`}`))
		require.Len(t, s.errs, 1)
		require.ErrorIs(t, s.errs[0], ErrWebhookStale)
	})
	t.Run("an undated event that cannot be read is reported once", func(t *testing.T) {
		s := newHookServer(t, WebhookHandlerOptions{MaxAge: time.Hour})
		assert.Equal(t, http.StatusBadRequest, s.post(`{"invoiceId":"p2_x"}`))
		require.Len(t, s.errs, 1)
		require.ErrorIs(t, s.errs[0], ErrWebhookUnparsed)
	})
	t.Run("a repeat of an undated event does not run again", func(t *testing.T) {
		s := newHookServer(t, WebhookHandlerOptions{MaxAge: time.Hour})
		for range 2 {
			assert.Equal(t, http.StatusOK, s.post(dated("")))
		}
		assert.Len(t, s.seen, 1)
	})
}

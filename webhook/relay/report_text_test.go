package relay

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

func TestReportText(t *testing.T) {
	target, err := newTarget(Target{URL: "https://a\u0085b.example/path"})
	require.NoError(t, err)
	require.Contains(t, queueFullError(target).Error(), `a\u{85}b.example`)
	code := "a\nb\u202e" + strings.Repeat("z", 509)
	e := &bankError{cause: &monobank.APIError{StatusCode: 400, ErrorCode: code}}
	require.Equal(t, "the bank answered HTTP 400", e.Error())
}

// Every report that names a target's host shows it escaped.
func TestReportsEscapeTheHost(t *testing.T) {
	const raw, escaped = "a\u0085b.example", `a\u{85}b.example`
	for name, tt := range map[string]struct {
		cause func(t *testing.T, onError func(error))
		want  string
	}{
		"dropped after an attempt": {func(t *testing.T, onError func(error)) {
			l := &attemptLog{answer: answerWith(classify(400))}
			r := newRelay(t, Options{Targets: []Target{{URL: "https://" + raw + "/path"}}, OnError: onError}, l)
			require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("a", "tx1", 1))))
			synctest.Wait()
		}, "relay: an event was dropped for the target at " + escaped + " after 1 attempts: HTTP 400"},
		"removed after FailureTTL": {func(t *testing.T, onError func(error)) {
			r, _, _ := failingTarget(t)
			// The API does not register such a host.
			tg := r.registrations(false)[0].target
			tg.host = raw
			r.onError = onError
			time.Sleep(25 * time.Hour)
			r.removeFailing(tg)
			require.Empty(t, r.Targets())
		}, "relay: the target at " + escaped + " was removed: every delivery failed for 24h0m0s"},
		"left at Shutdown": {func(t *testing.T, onError func(error)) {
			l := &attemptLog{answer: answerWith(classify(503))}
			r := newRelay(t, Options{Targets: []Target{{URL: "https://" + raw + "/path"}}, OnError: onError}, l)
			require.NoError(t, r.Forward(t.Context(), delivery(t, stmt("a", "tx1", 1))))
			synctest.Wait()
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			require.NoError(t, r.Shutdown(ctx))
		}, "relay: 1 deliveries to " + escaped + " not sent before Shutdown ended were dropped"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log errs
				tt.cause(t, log.add)
				require.Equal(t, tt.want+"\n", log.text())
			})
		})
	}
}

func TestRestoreRejectsControlCharacters(t *testing.T) {
	for _, row := range []storedTarget{
		{ID: "\n", Owner: ownerAdmin},
		{ID: newTargetID(), Owner: "\u0085", Slot: true},
	} {
		a := &api{}
		err := a.restoreTargets([]storedTarget{row})
		require.ErrorIs(t, err, errState)
		require.NotContains(t, err.Error(), "\n")
		require.NotContains(t, err.Error(), "\u0085")
		require.Empty(t, a.warnings)
	}
}

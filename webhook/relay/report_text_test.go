package relay

import (
	"strings"
	"testing"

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

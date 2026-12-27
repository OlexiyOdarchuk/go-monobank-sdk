package acquiring_test

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func TestJSONHandlerMaskBoundary(t *testing.T) {
	const marker = "synthetic-card-token"
	cards := []acquiring.WalletCard{{CardToken: marker}}
	var out bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&out, nil))
	log.Info("one", "card", cards[0])
	require.NotContains(t, out.String(), marker)
	out.Reset()
	log.Info("all", "cards", cards)
	require.Contains(t, out.String(), marker)
}

package monobanktest

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
)

// The ECDSA private key scalar D must not appear in anything printed from the
// signer, a copy of it included.
func TestAcquiringWebhookSigner_PrintsNoSecrets(t *testing.T) {
	s := NewAcquiringWebhookSigner(t)
	decD := s.priv.D.String()
	hexD := s.priv.D.Text(16)
	rawHexD := hex.EncodeToString(s.priv.D.Bytes())

	var out []string
	for _, v := range []any{s, *s} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d", "%q", "%x"} {
			out = append(out, fmt.Sprintf(verb, v))
		}
		out = append(out, fmt.Sprint(v), fmt.Sprintln(v))

		var text, js bytes.Buffer
		slog.New(slog.NewTextHandler(&text, nil)).Info("signer", "s", v)
		slog.New(slog.NewJSONHandler(&js, nil)).Info("signer", "s", v)
		out = append(out, text.String(), js.String())
	}
	for _, o := range out {
		assert.NotContains(t, o, decD, o)
		assert.NotContains(t, o, hexD, o)
		assert.NotContains(t, o, rawHexD, o)
	}
	// A masked value is still there to tell that the key is set.
	assert.Contains(t, fmt.Sprintf("%+v", s), "***")
}

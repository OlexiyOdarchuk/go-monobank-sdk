package auth

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCorpAuthMakerFormatMasksKey(t *testing.T) {
	m, err := NewCorpAuthMaker(secKey)
	require.NoError(t, err)
	d := m.privateKey.D.String()
	want := "{KeyID:" + m.KeyID + " privateKey:***}"
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(verb, m)
		if out != want {
			t.Errorf("%s = %q, want %q", verb, out, want)
		}
		for _, v := range []any{*m, m.New("rq"), m.NewPermissions(PermSt)} {
			if out := fmt.Sprintf(verb, v); strings.Contains(out, d) {
				t.Errorf("%s of %T printed the key: %s", verb, v, out)
			}
		}
	}
}

func TestCorpMasksTheRequestID(t *testing.T) {
	m, err := NewCorpAuthMaker(secKey)
	require.NoError(t, err)
	const id = "uLkwh3NzFAfEkj7urj5C7AU_"
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%d"} {
		assert.Equal(t, "{KeyID:"+m.KeyID+" requestId:***}", fmt.Sprintf(verb, m.New(id)))
		assert.Equal(t, "{KeyID:"+m.KeyID+" permissions:sp}", fmt.Sprintf(verb, m.NewPermissions(PermSt, PermPI)))
	}
	assert.Equal(t, "{}", fmt.Sprint(Corp{}))

	var log bytes.Buffer
	slog.New(slog.NewJSONHandler(&log, nil)).Info("x", "auth", m.New(id))
	assert.Contains(t, log.String(), m.KeyID)
	assert.NotContains(t, log.String(), id)
}

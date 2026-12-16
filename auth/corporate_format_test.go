package auth

import (
	"fmt"
	"strings"
	"testing"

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

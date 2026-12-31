package ack

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDo(t *testing.T) {
	refused, cut := errors.New("refused"), errors.New("cut")
	for name, tc := range map[string]struct {
		body string
		sent bool // the body came
		err  error
		want string // "" for a success
	}{
		"no body":              {"", false, nil, ""},
		"empty":                {" \n", true, nil, ""},
		"JSON":                 {"{}\n", true, nil, ""},
		"a page":               {"<html>MARK</html>", true, nil, "may have been done"},
		"refused":              {"", false, refused, "refused"},
		"cut before the end":   {`{"a":`, true, cut, "cut; the operation may have been done"},
		"cut after the object": {`{"a":1}`, true, cut, ""},
		"cut before the body":  {``, true, cut, "cut; the operation may have been done"},
	} {
		err := Do(func(body any) error {
			if tc.sent {
				_, _ = io.Copy(body.(io.Writer), struct{ io.Reader }{strings.NewReader(tc.body)}) //nolint:forcetypeassert // it is one
			}

			return tc.err
		})
		if tc.want == "" {
			require.NoError(t, err, name)

			continue
		}
		require.ErrorContains(t, err, tc.want, name)
		assert.NotContains(t, err.Error(), "MARK")
		assert.Equal(t, tc.err != nil, errors.Is(err, tc.err), name)
	}
}

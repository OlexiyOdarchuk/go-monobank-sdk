package jsonfield_test

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
)

func TestWithoutMark(t *testing.T) {
	const mark = "\xef\xbb\xbf"
	broken := errors.New("broken")
	for in, want := range map[string]string{
		"": "", "{}": "{}", mark: "", mark + "{}": "{}", mark + mark + "{}": mark + "{}",
		" " + mark: " " + mark, "\xef\xbb": "\xef\xbb", "\xef\xbb{}": "\xef\xbb{}", "1": "1", mark + `{"a":"` + mark + `"}`: `{"a":"` + mark + `"}`,
	} {
		assert.Equal(t, want, string(jsonfield.WithoutMark([]byte(in))), "%q", in)
		for name, r := range map[string]io.Reader{
			"whole": strings.NewReader(in), "by one byte": iotest.OneByteReader(strings.NewReader(in)),
			"data with the end": iotest.DataErrReader(strings.NewReader(in)),
		} {
			s := &jsonfield.MarkSkipper{R: r}
			got, err := io.ReadAll(s)
			assert.NoError(t, err)
			assert.Equal(t, want, string(got), "%q, %s", in, name)
			assert.Equal(t, want != in, s.Skipped, "%q, %s", in, name)
		}
		got, err := io.ReadAll(&jsonfield.MarkSkipper{R: io.MultiReader(strings.NewReader(in), iotest.ErrReader(broken))})
		assert.Equal(t, want, string(got), "%q", in)
		assert.ErrorIs(t, err, broken, "%q", in)
	}
	assert.Equal(t, mark+"{}", string(jsonfield.WithMark([]byte("{}"))))
}

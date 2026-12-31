package errcode

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMarks(t *testing.T) {
	ctx := t.Context()
	for name, tc := range map[string]struct {
		ctx    context.Context
		want   Mark
		marked bool
	}{
		"none":              {ctx, 0, false},
		"strict":            {Strict(ctx), strict, true},
		"data":              {Data(ctx), data, true},
		"data, strict":      {Strict(Data(ctx)), data, true},
		"strict, taken off": {Without(Strict(ctx)), 0, false},
		"nil":               {nil, 0, false},
		"nil, strict":       {Strict(nil), 0, false}, //nolint:staticcheck // net/http is to refuse it
	} {
		assert.Equal(t, tc.want, Of(tc.ctx), name)
		assert.Equal(t, tc.marked, IsMarked(tc.ctx), name)
	}
	assert.Nil(t, Strict(nil)) //nolint:staticcheck // as above
	assert.Nil(t, Data(nil))   //nolint:staticcheck // as above
}

// The rule of #633 and #663.
func TestMark_Refused(t *testing.T) {
	type showsCode struct{ ErrCode string }
	type showsText struct {
		ErrorDescription string `json:"errorDescription"`
	}
	const (
		alone, beside = `{"%":"X"}`, `{"%":"X","invoiceId":"a"}`
		all           = "errCode errorCode errorDescription"
	)
	for name, tc := range map[string]struct {
		mark    Mark
		v       any
		failure bool   // the status is not a 2xx
		refused string // the fields that are an error beside data too
	}{
		"strict":                  {strict, new([]byte), false, all},
		"strict, a model":         {strict, new(showsCode), false, all},
		"data":                    {data, new(bytes.Buffer), false, "errorCode errorDescription"},
		"no result":               {0, nil, false, all},
		"bytes":                   {0, new([]byte), false, ""},
		"a writer":                {0, new(bytes.Buffer), false, ""},
		"a map":                   {0, new(map[string]any), false, ""},
		"a model":                 {0, new(struct{ ID string }), false, all},
		"a model with the code":   {0, new(showsCode), false, "errorCode errorDescription"},
		"a model with the text":   {0, new(showsText), false, "errCode errorCode"},
		"strict, an error status": {strict, new([]byte), true, ""},
		"data, an error status":   {data, new([]byte), true, ""},
		"no result, error status": {0, nil, true, ""},
	} {
		for _, field := range []string{"errCode", "errorCode", "errorDescription"} {
			at := func(body string) []byte { return bytes.ReplaceAll([]byte(body), []byte("%"), []byte(field)) }
			assert.True(t, tc.mark.Refused(at(alone), tc.v, !tc.failure), "%s: %s alone", name, field)
			assert.Equal(t, bytes.Contains([]byte(tc.refused), []byte(field)),
				tc.mark.Refused(at(beside), tc.v, !tc.failure), "%s: %s beside data", name, field)
			assert.True(t, tc.mark.Refused(at(`{"%":true}`), tc.v, !tc.failure), "%s: %s true", name, field)
			for _, body := range []string{`{"%":" ","id":"a"}`, `{"%":null}`, `{"%":false}`, `{"%":[{}]}`, `[{"%":"X"}]`, `{"id":"a"}`, ``} {
				assert.False(t, tc.mark.Refused(at(body), tc.v, !tc.failure), "%s: %s", name, at(body))
			}
		}
	}
}

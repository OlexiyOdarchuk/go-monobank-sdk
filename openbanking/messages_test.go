package openbanking

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// The entries of apiClientMessages are the answer when at least one of them
// is an object, and those of tppMessages otherwise. The lists are not
// merged. The Rust SDK reads the two the same way.
func TestMessages_whichList(t *testing.T) {
	const (
		api = `{"category":"ERROR","code":"API","text":"a"}`
		tpp = `{"category":"ERROR","code":"TPP","text":"t"}`
	)
	tests := []struct {
		name string
		body string
		want []string // the codes; nil: no list at all
	}{
		{"only apiClientMessages", `{"apiClientMessages":[` + api + `]}`, []string{"API"}},
		{"only tppMessages", `{"tppMessages":[` + tpp + `]}`, []string{"TPP"}},
		{"both", `{"apiClientMessages":[` + api + `],"tppMessages":[` + tpp + `]}`, []string{"API"}},
		{"both, tppMessages first", `{"tppMessages":[` + tpp + `],"apiClientMessages":[` + api + `]}`, []string{"API"}},
		{"both, tppMessages longer", `{"apiClientMessages":[` + api + `],"tppMessages":[` + tpp + `,` + tpp + `]}`, []string{"API"}},
		{"both, an empty object is an object", `{"apiClientMessages":[{}],"tppMessages":[` + tpp + `]}`, []string{""}},
		{"both, an object after another type", `{"apiClientMessages":[7,` + api + `],"tppMessages":[` + tpp + `]}`, []string{"API"}},

		{"no object in apiClientMessages", `{"apiClientMessages":[7,"x",null,true,[` + api + `]],"tppMessages":[` + tpp + `]}`, []string{"TPP"}},
		{"apiClientMessages empty", `{"apiClientMessages":[],"tppMessages":[` + tpp + `]}`, []string{"TPP"}},
		{"apiClientMessages null", `{"apiClientMessages":null,"tppMessages":[` + tpp + `]}`, []string{"TPP"}},
		{"apiClientMessages a number", `{"apiClientMessages":5,"tppMessages":[` + tpp + `]}`, []string{"TPP"}},
		{"apiClientMessages an object", `{"apiClientMessages":` + api + `,"tppMessages":[` + tpp + `]}`, []string{"TPP"}},
		{"apiClientMessages a string after the list", `{"tppMessages":[` + tpp + `],"apiClientMessages":"x"}`, []string{"TPP"}},
		{"others of tppMessages skipped", `{"tppMessages":[1,` + tpp + `,null,"x",` + api + `,[]]}`, []string{"TPP", "API"}},
		{"tppMessages of another type", `{"apiClientMessages":[` + api + `],"tppMessages":5}`, []string{"API"}},
		{"tppMessages an object", `{"apiClientMessages":[` + api + `],"tppMessages":` + tpp + `}`, []string{"API"}},

		// The last value of a repeated field decides, as in the Rust SDK.
		{"another type then a list", `{"apiClientMessages":5,"apiClientMessages":[` + api + `]}`, []string{"API"}},
		{"another type then a list, and tppMessages", `{"apiClientMessages":5,"apiClientMessages":[` + api + `],"tppMessages":[` + tpp + `]}`, []string{"API"}},
		{"a list then another type, and tppMessages", `{"apiClientMessages":[` + api + `],"apiClientMessages":5,"tppMessages":[` + tpp + `]}`, []string{"TPP"}},
		{"tppMessages then another type", `{"tppMessages":[` + tpp + `],"tppMessages":5}`, nil},
		{"another type then tppMessages", `{"tppMessages":5,"tppMessages":[` + tpp + `]}`, []string{"TPP"}},

		{"no object in tppMessages", `{"tppMessages":[7,"x",null]}`, []string{}},
		{"tppMessages empty", `{"tppMessages":[]}`, []string{}},
		{"no object in either", `{"apiClientMessages":[7],"tppMessages":["x"]}`, []string{}},
		{"empty list and no list", `{"apiClientMessages":[],"tppMessages":5}`, []string{}},
		{"no list and an empty list", `{"apiClientMessages":5,"tppMessages":[]}`, []string{}},

		{"neither field", `{"other":[` + tpp + `]}`, nil},
		{"both null", `{"apiClientMessages":null,"tppMessages":null}`, nil},
		{"neither is a list", `{"apiClientMessages":5,"tppMessages":` + tpp + `}`, nil},
		{"tppMessages an object alone", `{"tppMessages":` + tpp + `}`, nil},
		{"tppMessages deeper", `{"error":{"tppMessages":[` + tpp + `]}}`, nil},
		{"truncated after tppMessages", `{"tppMessages":[` + tpp + `]`, nil},
		{"text after the object", `{"tppMessages":[` + tpp + `]} tail`, nil},
		{"list of envelopes", `[{"tppMessages":[` + tpp + `]}]`, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			msgs := Messages(&monobank.APIError{Body: []byte(tc.body)})
			if tc.want == nil {
				assert.Nil(t, msgs)

				return
			}
			require.NotNil(t, msgs, "a list gives a list, even without a message in it")
			codes := []string{}
			for _, m := range msgs {
				codes = append(codes, m.Code)
			}
			assert.Equal(t, tc.want, codes)
		})
	}
}

// An entry of tppMessages is read by the rules of apiClientMessages: a
// number in the code stays as written, and a field of another type is left
// empty beside the others.
func TestMessages_tppFieldTypes(t *testing.T) {
	msgs := Messages(&monobank.APIError{Body: []byte(`{"tppMessages":[
		{"category":"ERROR","code":1001.0,"text":"bad"},
		{"category":5,"code":"FORMAT_ERROR","text":["x"]},
		{"category":"WARNING","code":{"id":1},"text":"odd"}
	]}`)})
	assert.Equal(t, []ClientMessage{
		{Category: "ERROR", Code: "1001.0", Text: "bad"},
		{Code: "FORMAT_ERROR"},
		{Category: "WARNING", Text: "odd"},
	}, msgs)
}

// APIError.Body keeps the byte order mark that the client skipped.
func TestMessages_byteOrderMark(t *testing.T) {
	want := []ClientMessage{{Category: "ERROR", Code: "TOKEN_INVALID", Text: "no"}}
	for _, list := range []string{"tppMessages", "apiClientMessages"} {
		body := `{"` + list + `":[{"category":"ERROR","code":"TOKEN_INVALID","text":"no"}]}`
		assert.Equal(t, want, Messages(&monobank.APIError{StatusCode: 401, Body: []byte("\ufeff" + body)}), list)
		assert.Nil(t, Messages(&monobank.APIError{StatusCode: 401, Body: []byte("\ufeff\ufeff" + body)}), list)
	}
}

// The error of a real call, with the body fakeBank answers a refused
// DELETE with.
func TestMessages_tppThroughClient(t *testing.T) {
	for _, tc := range deleteCases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeBank{deletes: []int{http.StatusBadRequest}, statusCode: http.StatusOK, statusBody: tc.done}
			err := tc.call(context.Background(), f.serve(t, tc.statusPath))
			assertStatusError(t, err, http.StatusBadRequest)
			assert.Equal(t, []ClientMessage{{Category: "ERROR", Code: "FORMAT_ERROR"}}, Messages(err))
		})
	}
}

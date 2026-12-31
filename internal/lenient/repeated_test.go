package lenient

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// encoding/json reads a key in any letter case, the long s for an s included,
// and of repeated ones takes the last.
func TestRepeated(t *testing.T) {
	type row struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	type answer struct {
		row
		Until time.Time `json:"validUntil"`
		Rows  []row     `json:"rows"`
		One   *row      `json:"one"`
		Skip  string    `json:"-"`
	}
	for body, want := range map[string]string{
		`{"id":"a","id":"b"}`:                             "id",
		`{"id":"a","id":"a"}`:                             "id",
		`{"id":null,"ID":"a"}`:                            "id",
		`{"\u0069d":"a","id":"a"}`:                        "id",
		`{"status":"a","ſtatus":"b"}`:                     "status",
		`{"validUntil":null,"new":1,"VALIDUNTIL":"MARK"}`: "validUntil",
		`{"rows":[],"rows":[]}`:                           "rows",
		`{"rows":[{"id":"a"},{"status":"a","Status":1}]}`: "rows[].status",
		`{"one":{"id":1,"id":2}}`:                         "one.id",
		`{"errCode":"X","errCode":null}`:                  "errCode",
		`{"ERRORCODE":"","errorCode":""}`:                 "errorCode",
		`{"errorDescription":"","errorDescription":""}`:   "errorDescription",

		`{"id":"a","rows":[{"id":"a"},{"id":"a"}],"one":{"id":"a"}}`: "",
		`{"MARK":1,"MARK":2,"id":"a"}`:                               "",
		`{"new":{"id":1,"id":2}}`:                                    "",
		`{"one":{"errCode":1,"errCode":2}}`:                          "",
		`{"skip":1,"skip":2}`:                                        "",
		`[]`:                                                         "", `null`: "", `"id"`: "", `{}`: "",
	} {
		err := Repeated([]byte(body), new(answer))
		if want == "" {
			assert.NoError(t, err, body)
		} else {
			assert.EqualError(t, err, `field "`+want+`" is repeated`, body)
		}
		for name, into := range map[string]*Answer{"Once": Into(new(answer)).Once(), "Strict": Strict(new(answer))} {
			err := json.Unmarshal([]byte(body), into)
			if want != "" {
				var repeated RepeatedError
				assert.ErrorAs(t, err, &repeated, "%s %s", name, body)
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(`{"id":"a","id":"b"}`), Into(new(answer))))
	// Strict leaves nothing out.
	require.Error(t, json.Unmarshal([]byte(`{"id":5}`), Strict(new(answer))))
	require.NoError(t, json.Unmarshal([]byte(`{"id":5}`), Into(new(answer)).Once()))
}

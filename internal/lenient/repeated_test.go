package lenient

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"runtime"
	"strings"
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
		for name, into := range map[string]*Answer{"Into": Into(new(answer)), "Strict": Strict(new(answer))} {
			err := json.Unmarshal([]byte(body), into)
			if want != "" {
				var repeated RepeatedError
				assert.ErrorAs(t, err, &repeated, "%s %s", name, body)
			}
		}
	}
	// Strict leaves nothing out.
	require.Error(t, json.Unmarshal([]byte(`{"id":5}`), Strict(new(answer))))
	require.NoError(t, json.Unmarshal([]byte(`{"id":5}`), Into(new(answer))))
}

type tree struct {
	ID   json.RawMessage `json:"id"`
	Kind json.RawMessage `json:"kind"`
	One  *tree           `json:"one"`
	Rows []tree          `json:"rows"`
}

// Repeated finds what a plain walk finds that knows which field it has put in
// twice, and Fill reads each field that came once, and only those.
func TestRepeated_property(t *testing.T) {
	names := []string{"id", "ID", "Id", "kind", "Kind", "\u212aind", `\u0069d`, "one", "rows", "new", "news", "nеw", "a b", `q\"`}
	field := map[string]string{"id": "id", "ID": "id", "Id": "id", `\u0069d`: "id", "kind": "kind", "Kind": "kind", "\u212aind": "kind", "one": "one", "rows": "rows"}
	found := 0
	for seed := range uint64(5000) {
		rnd := rand.New(rand.NewPCG(seed, 677))
		repeated := false
		var object func(depth int, read bool) string
		object = func(depth int, read bool) string {
			times := map[string]int{}
			var out []string
			n := rnd.IntN(4)
			if rnd.IntN(50) == 0 {
				n = 70 // more than are compared one with another
			}
			for i := range n {
				name := names[rnd.IntN(len(names))]
				if n == 70 && i > 0 {
					name = fmt.Sprintf("n%d", i)
				}
				value := []string{"1", `"id"`, `"a\"b:"`, "null", `{"new":1,"new":2}`}[rnd.IntN(5)]
				switch of := field[name]; {
				case of == "one" && depth < 3:
					value = object(depth+1, read)
				case of == "rows" && depth < 3:
					value = "[" + object(depth+1, read) + " , " + object(depth+1, read) + "]"
				case of == "one", of == "rows":
					value = "null"
				case of == "" && depth < 3 && rnd.IntN(3) == 0:
					value = object(depth+1, false) // nobody reads it
				}
				if of := field[name]; of != "" {
					if times[of]++; times[of] > 1 && read {
						repeated = true
					}
				}
				out = append(out, `"`+name+`"`+[]string{"", " ", "\n\t"}[rnd.IntN(3)]+`:`+value)
			}

			return "{" + strings.Join(out, ", ") + "}"
		}
		body := object(0, true)
		require.True(t, json.Valid([]byte(body)), body)
		err := Repeated([]byte(body), new(tree))
		require.Equal(t, repeated, err != nil, "%s: %v", body, err)
		if repeated {
			found++
		}
		once := Once([]byte(body), new(tree))
		require.NoError(t, Repeated(once, new(tree)), "%s: %s", body, once)
		if !repeated {
			var want, got tree
			require.NoError(t, json.Unmarshal([]byte(body), &want))
			require.NoError(t, json.Unmarshal(once, &got))
			require.Equal(t, want, got, body)
		}
	}
	assert.Greater(t, found, 300)
}

func TestUnmarshal_keepsTheOthers(t *testing.T) {
	var out tree
	err := Unmarshal([]byte(`{"id":1,"kind":2,"KIND":3,"rows":[{"id":4,"id":5,"kind":6}]}`), &out)
	require.EqualError(t, err, `field "kind" is repeated`)
	assert.Equal(t, tree{ID: json.RawMessage("1"), Rows: []tree{{Kind: json.RawMessage("6")}}}, out)
}

// The error codes count in an answer, in a row only if the model has them.
func TestRepeatedInRow(t *testing.T) {
	type row struct {
		ID string `json:"id"`
	}
	type coded struct {
		ErrCode string `json:"errCode"`
	}
	const twice = `{"id":"a","errCode":"","ERRCODE":""}`
	require.EqualError(t, Repeated([]byte(twice), new(row)), `field "errCode" is repeated`)
	require.NoError(t, RepeatedInRow([]byte(twice), new(row)))
	require.EqualError(t, RepeatedInRow([]byte(twice), new(coded)), `field "errCode" is repeated`)
	require.EqualError(t, RepeatedInRow([]byte(`{"id":"a","Id":"b"}`), new(row)), `field "id" is repeated`)

	var got row
	require.NoError(t, UnmarshalRow([]byte(twice), &got))
	assert.Equal(t, row{"a"}, got)
	require.Error(t, Unmarshal([]byte(twice), &got))
	require.NoError(t, IntoRow(&got).UnmarshalJSON([]byte(twice)))
	require.Error(t, Into(&got).UnmarshalJSON([]byte(twice)))
}

// Data nested deeper than encoding/json reads is not kept track of, and at that
// depth a repeated field is still found.
func TestRepeated_deep(t *testing.T) {
	deep := bytes.Repeat([]byte{'['}, 8<<20)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	require.NoError(t, Repeated(deep, new(struct{})))
	runtime.ReadMemStats(&after)
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(1<<20))

	const nested = 10_000 - 1 // in the object
	body := `{"x":` + strings.Repeat("[", nested) + strings.Repeat("]", nested) + `,"a":1,"a":2}`
	require.True(t, json.Valid([]byte(body)))
	require.Error(t, Repeated([]byte(body), new(struct {
		A int `json:"a"`
	})))
}

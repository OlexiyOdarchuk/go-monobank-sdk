package monobank_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
)

// node is a JSON value whose objects keep the order of their fields.
type node struct {
	raw    string // of a value that is no object
	fields []nodeField
}

type nodeField struct {
	name  string
	value *node
}

func parseNode(t *testing.T, text string) *node {
	t.Helper()
	if !strings.HasPrefix(strings.TrimSpace(text), "{") {
		return &node{raw: text}
	}
	n := &node{fields: []nodeField{}}
	dec := json.NewDecoder(strings.NewReader(text))
	_, err := dec.Token()
	require.NoError(t, err)
	for dec.More() {
		name, err := dec.Token()
		require.NoError(t, err)
		var raw json.RawMessage
		require.NoError(t, dec.Decode(&raw))
		n.fields = append(n.fields, nodeField{name.(string), parseNode(t, string(raw))})
	}

	return n
}

func (n *node) String() string {
	if n.fields == nil {
		return n.raw
	}
	out := make([]string, len(n.fields))
	for i, f := range n.fields {
		out[i] = `"` + f.name + `":` + f.value.String()
	}

	return "{" + strings.Join(out, ",") + "}"
}

// objects calls visit with every object of n.
func (n *node) objects(visit func(*node)) {
	if n.fields != nil {
		visit(n)
	}
	for _, f := range n.fields {
		f.value.objects(visit)
	}
}

// In every answer of every method: a field that the method cannot do without is
// an error when it comes twice, whatever the two are, and one that nobody knows
// is not (point 2 of #677).
func TestEveryCall_repeatedField(t *testing.T) {
	if testing.Short() {
		t.Skip("compares a table, one call after another")
	}
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)))
		bank := &replies{}
		writes, reads := allCalls(t, bank)
		for name, w := range writes {
			checkRepeatedFields(t, bank, name, w, true)
		}
		for name, w := range reads {
			// As in checkErrCodeInSuccess.
			checkRepeatedFields(t, bank, name, w, name == "corporate.Auth" || name == "acquiring.Receipt")
		}
	})
}

func checkRepeatedFields(t *testing.T, bank *replies, name string, w writeCall, write bool) {
	t.Helper()
	status := http.StatusOK
	if !slices.Contains(w.expected, http.StatusOK) {
		status = w.expected[0]
	}
	if status == http.StatusNoContent || notAnObject[name] {
		return // lists are in TestLists_unreadableRows
	}
	root := parseNode(t, "{"+goodAnswer(name)+"}")
	ask := func() error {
		bank.sent, bank.list = 0, []reply{{status, root.String(), false}}

		return w.call()
	}
	require.NoError(t, ask(), name)
	// These three are read of every answer.
	for _, field := range errorFields {
		body := `{"` + field + `":null,` + goodAnswer(name) + `,"` + strings.ToUpper(field) + `":null}`
		bank.sent, bank.list = 0, []reply{{status, body, false}}
		err := w.call()
		require.ErrorContains(t, err, `field "`+field+`" is repeated`, "%s: %s", name, body)
		assert.Equal(t, write, monobank.MayHaveBeenDone(err), "%s: %v", name, err)
	}
	needed := 0
	root.objects(func(obj *node) {
		whole := obj.fields
		defer func() { obj.fields = whole }()
		for i, f := range whole {
			obj.fields = slices.Delete(slices.Clone(whole), i, i+1)
			if obj.fields == nil {
				obj.fields = []nodeField{}
			}
			if ask() == nil {
				continue // the method may not read it
			}
			needed++
			for _, twice := range [][]nodeField{
				{f, f},
				{{f.name, &node{raw: "null"}}, f},
				{f, {strings.ToUpper(f.name), &node{raw: `"MARK"`}}},
			} {
				obj.fields = slices.Concat(whole[:i], twice, whole[i+1:])
				err := ask()
				if !assert.Error(t, err, "%s: %s", name, root) {
					continue
				}
				assert.Contains(t, err.Error(), f.name, name)
				assert.Contains(t, err.Error(), "repeated", name)
				assert.NotContains(t, err.Error(), "MARK", name)
				assert.Equal(t, write, monobank.MayHaveBeenDone(err), "%s: %v", name, err)
				assert.Equal(t, 1, bank.sent, "%s: a repeat of the call would answer the same", name)
			}
		}
		news := nodeField{"zzNew", &node{raw: "1"}}
		obj.fields = slices.Concat([]nodeField{news}, whole, []nodeField{news, {"ZZNEW", &node{raw: `{"a":1,"a":2}`}}})
		require.NoError(t, ask(), "%s: %s", name, root)
	})
	switch name {
	case "acquiring.Terminals", "acquiring.T2PPaymentStatus", "acquiring.POSTransactionCancelStatus", "acquiring.Receipt": // all may be missing
		return
	}
	if !write {
		assert.Positive(t, needed, name)
	}
}

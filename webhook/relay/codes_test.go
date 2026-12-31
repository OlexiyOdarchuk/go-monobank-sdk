package relay

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/relaycode"
)

// The codes that the relay answers with, those in its documentation and those
// of internal/relaycode are the same.
func TestErrorCodes(t *testing.T) {
	names, err := filepath.Glob("*.go")
	require.NoError(t, err)
	var used, documented []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ParseComments)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if typ, ok := lit.Type.(*ast.Ident); !ok || typ.Name != "apiError" {
				return true
			}
			code := ""
			for _, e := range lit.Elts {
				if kv, ok := e.(*ast.KeyValueExpr); ok && kv.Key.(*ast.Ident).Name == "code" {
					value, ok := kv.Value.(*ast.BasicLit)
					require.True(t, ok, "%s: the code is not a literal", name)
					code, err = strconv.Unquote(value.Value)
					require.NoError(t, err)
				}
			}
			require.NotEmpty(t, code, "%s: an apiError without a code", name)
			used = append(used, code)

			return true
		})
		if name == "doc.go" {
			for _, m := range regexp.MustCompile(`(?m)^\t\d{3}  ([A-Z_]+) `).FindAllStringSubmatch(file.Doc.Text(), -1) {
				documented = append(documented, m[1])
			}
		}
	}
	unique := func(s []string) []string { slices.Sort(s); return slices.Compact(s) }
	want := slices.Sorted(slices.Values(relaycode.All))
	assert.Equal(t, want, unique(used))
	assert.Equal(t, want, unique(documented))
}

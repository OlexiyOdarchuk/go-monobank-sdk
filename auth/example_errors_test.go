package auth_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// The corporate registration example is code people copy, so it must not
// discard the errors of the calls it makes. This parses the example source
// and fails if the error result of one of those calls is assigned to _.
func TestExampleDoesNotDiscardErrors(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "example_test.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	checked := map[string]bool{"ReadFile": true, "RegistrationStatus": true}
	ast.Inspect(f, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Rhs) != 1 || len(as.Lhs) != 2 {
			return true
		}
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !checked[sel.Sel.Name] {
			return true
		}
		if id, ok := as.Lhs[1].(*ast.Ident); ok && id.Name == "_" {
			t.Errorf("%s: the error of %s is discarded", fset.Position(as.Pos()), sel.Sel.Name)
		}
		return true
	})
}

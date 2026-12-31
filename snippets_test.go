package monobank_test

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blankErrLines returns the 1-based numbers of the lines of a code snippet
// that throw away the last result of a call with the blank identifier: the
// shape of `x, _ := f()` and `_ = f()`. For a call that returns an error that
// leaves the caller of a copied snippet with a nil value.
func blankErrLines(snippet string) []int {
	var lines []int
	for i, line := range strings.Split(snippet, "\n") {
		if blankCall.MatchString(line) {
			lines = append(lines, i+1)
		}
	}

	return lines
}

// blankCall needs a word character before the opening parenthesis, so that
// a type assertion (`v, _ := x.(T)`) is not taken for a call.
var blankCall = regexp.MustCompile(`(,\s*_\s*:?=|^\s*_\s*=)\s*[\w.]*\w\(`)

func TestBlankErrLines(t *testing.T) {
	tests := []struct {
		name    string
		snippet string
		want    []int
	}{
		{"short declaration", "x, _ := cli.Do(ctx)", []int{1}},
		{"assignment", "x, _ = cli.Do(ctx)", []int{1}},
		{"three values", "a, b, _ := f()", []int{1}},
		{"both blank", "_, _ = f()", []int{1}},
		{"single blank", "_ = cli.Close()", []int{1}},
		{"indented, second line", "cli := New()\n\tinfo, _ := cli.ClientInfo(ctx) // comment", []int{2}},
		{"error kept", "x, err := cli.Do(ctx)", nil},
		{"blank first", "_, err := cli.Do(ctx)", nil},
		{"blank first in if", "if _, err := cli.Do(ctx); err != nil {", nil},
		{"range", "for _, v := range xs {", nil},
		{"blank is not a call", "_ = cli", nil},
		{"type assertion", "v, _ := x.(T)", nil},
		{"map lookup", "v, _ := m[k]", nil},
		{"empty", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, blankErrLines(tt.snippet))
		})
	}
}

// TestSnippetsDoNotDiscardErrors fails for a code example that throws away
// the error of a call with `_`: in a godoc comment, in an Example function,
// or in a Go block of a Markdown file. People copy these, and what the call
// returned beside the discarded error is nil when it failed. A snippet that
// has no use for the error handles it all the same (`return err`, or
// `log.Fatal(err)` in a main).
//
// It reads text only, so it sees an assignment with `_` and no other kind of
// ignored error: a call statement whose error is dropped, or a variable
// named err that nothing checks. An Example function without an `// Output:`
// comment is compiled and never run, so it is read here and nowhere else.
func TestSnippetsDoNotDiscardErrors(t *testing.T) {
	if testing.Short() {
		t.Skip("reads the sources")
	}
	var blocks, examples, fences int
	fset := token.NewFileSet()
	require.NoError(t, filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if name := d.Name(); name == "testdata" || path != "." && name[0] == '.' {
				return fs.SkipDir
			}

			return nil
		}
		switch filepath.Ext(path) {
		case ".go":
			f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
			if err != nil {
				return err
			}
			for _, code := range godocCodeBlocks(fset, f) {
				blocks++
				for _, n := range blankErrLines(code.text) {
					t.Errorf("%s:%d: godoc example discards an error with _", path, code.line+n-1)
				}
			}
			if strings.HasSuffix(path, "_test.go") {
				at, read := exampleBlankErrs(fset, f)
				examples += read
				for _, pos := range at {
					t.Errorf("%s: Example function discards an error with _", pos)
				}
			}
		case ".md":
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			lines, read, err := markdownBlankErrs(file)
			if err != nil {
				return err
			}
			fences += read
			for _, n := range lines {
				t.Errorf("%s:%d: Go block discards an error with _", path, n)
			}
		}

		return nil
	}))

	// So that a change that hides every example from the check fails it.
	assert.Greater(t, blocks, 100, "godoc code blocks read")
	assert.Greater(t, examples, 50, "Example functions read")
	assert.Greater(t, fences, 30, "Go blocks of Markdown read")
}

type codeBlock struct {
	text string
	line int // line of the first line of the block in its file
}

// godocCodeBlocks returns the indented lines of the // comments of a file,
// which godoc shows as code (gofmt indents them with a tab), one block per
// run of such lines. A blank comment line does not end a block, so a snippet
// with a gap stays one.
func godocCodeBlocks(fset *token.FileSet, f *ast.File) []codeBlock {
	var blocks []codeBlock
	for _, group := range f.Comments {
		var cur []string
		first := 0
		flush := func() {
			// A blank line that ended up last is the gap before prose.
			for len(cur) > 0 && cur[len(cur)-1] == "" {
				cur = cur[:len(cur)-1]
			}
			if len(cur) > 0 {
				blocks = append(blocks, codeBlock{strings.Join(cur, "\n"), first})
			}
			cur = nil
		}
		for _, c := range group.List {
			text, ok := strings.CutPrefix(c.Text, "//")
			if !ok {
				continue
			}
			switch {
			case strings.HasPrefix(text, "\t"):
				if len(cur) == 0 {
					first = fset.Position(c.Pos()).Line
				}
				cur = append(cur, text)
			case strings.TrimSpace(text) == "" && len(cur) > 0:
				cur = append(cur, "")
			default:
				flush()
			}
		}
		flush()
	}

	return blocks
}

func TestGodocCodeBlocks(t *testing.T) {
	src := `package p

// Prose before.
//
//	a, _ := f()
//
//	b := g()
//
// Prose between.
//
//	c, _ := h()
func F() {}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", src, parser.ParseComments)
	require.NoError(t, err)

	blocks := godocCodeBlocks(fset, f)
	require.Len(t, blocks, 2)
	// The gap between a and b does not end the block, so a is line 1 of it.
	assert.Equal(t, codeBlock{"\ta, _ := f()\n\n\tb := g()", 5}, blocks[0])
	assert.Equal(t, codeBlock{"\tc, _ := h()", 11}, blocks[1])
	assert.Equal(t, []int{1}, blankErrLines(blocks[0].text))
}

// exampleBlankErrs returns the positions of the assignments in the Example
// functions of a test file that throw away the last result of a call, and how
// many Example functions the file has.
func exampleBlankErrs(fset *token.FileSet, f *ast.File) (at []token.Position, read int) {
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "Example") {
			continue
		}
		read++
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Rhs) != 1 {
				return true
			}
			if _, isCall := as.Rhs[0].(*ast.CallExpr); !isCall {
				return true
			}
			if id, ok := as.Lhs[len(as.Lhs)-1].(*ast.Ident); ok && id.Name == "_" {
				at = append(at, fset.Position(as.Pos()))
			}

			return true
		})
	}

	return at, read
}

func TestExampleBlankErrs(t *testing.T) {
	src := `package p_test

func ExampleBad() {
	a, _ := f()
	_ = g()
	for _, v := range xs {
		_ = v
	}
	b, _ := x.(T)
	var c, d = f()
	if e, _ := h(); e {
	}
}

func ExampleGood() {
	a, err := f()
	_, err = g()
	_, _ = a, err
}

func helper() {
	a, _ := f()
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p_test.go", src, 0)
	require.NoError(t, err)

	at, read := exampleBlankErrs(fset, f)
	assert.Equal(t, 2, read, "helper is not an Example")
	var lines []int
	for _, pos := range at {
		lines = append(lines, pos.Line)
	}
	// a, _ := f(); _ = g(); and the one in the if. Not the type assertion, not
	// `_, err =` (blank first), not helper.
	assert.Equal(t, []int{4, 5, 11}, lines)
}

// markdownBlankErrs returns the numbers of the lines of the Go blocks of a
// Markdown text that throw away an error, and how many Go blocks it has. A
// fence of another language, or with none, is skipped whole.
func markdownBlankErrs(r io.Reader) (lines []int, read int, err error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var cur []string
	inGo, inOther := false, false
	first, lineNo := 0, 0
	for scanner.Scan() {
		lineNo++
		line := scanner.Text()
		if fence, ok := strings.CutPrefix(strings.TrimSpace(line), "```"); ok {
			switch {
			case inGo:
				read++
				for _, n := range blankErrLines(strings.Join(cur, "\n")) {
					lines = append(lines, first+n-1)
				}
				cur, inGo = nil, false
			case inOther:
				inOther = false
			case fence == "go":
				inGo, first = true, lineNo+1
			default:
				inOther = true
			}

			continue
		}
		if inGo {
			cur = append(cur, line)
		}
	}

	return lines, read, scanner.Err()
}

func TestMarkdownBlankErrs(t *testing.T) {
	md := "Text with x, _ := f() outside a block.\n" + // 1
		"\n" + // 2
		"```go\n" + // 3
		"cli := New()\n" + // 4
		"x, _ := cli.Do(ctx)\n" + // 5
		"y, err := cli.Do(ctx)\n" + // 6
		"```\n" + // 7
		"\n" + // 8
		"```sh\n" + // 9
		"x, _ := not_go()\n" + // 10
		"```\n" + // 11
		"\n" + // 12
		"```\n" + // 13
		"x, _ := no_language()\n" + // 14
		"```\n" + // 15
		"\n" + // 16
		"```go\n" + // 17
		"_ = cli.Close()\n" + // 18
		"```\n" // 19

	lines, read, err := markdownBlankErrs(strings.NewReader(md))
	require.NoError(t, err)
	assert.Equal(t, []int{5, 18}, lines)
	assert.Equal(t, 2, read)
}

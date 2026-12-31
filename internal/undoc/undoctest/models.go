package undoctest

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
)

// operatorsComment is a type with constants that must not be an enum: by the
// spec the field may also hold free text.
const operatorsComment = "corporate.RenameCause"

// Models checks what the package in the current directory says of its
// answers, which are decoded into the types answers. Every constant of its
// enums is known, every string type of its own but [operatorsComment] is an
// enum, every enum is in an answer, an unknown value is reported
// for each place an enum has in a body, and the report server knows all the
// names and the endpoints of the requests.
func Models(t *testing.T, pkgPath string, pkg *undocopt.Package, answers ...reflect.Type) {
	t.Helper()
	missing, err := MissingEnums(".", pkgPath, pkg.Models)
	if err != nil || missing != nil {
		t.Errorf("constants the enums lack: %v, error %v", missing, err)
	}
	for _, problem := range pkg.Models.Undescribed(answers...) {
		if !strings.HasSuffix(problem, ": the enum "+operatorsComment) {
			t.Error(problem)
		}
	}
	vocab := undoc.SharedVocab()
	models := slices.Clone(answers)
	for where, model := range pkg.Requests {
		models = append(models, model)
		if !vocab.HasWhere(where) {
			t.Errorf("%s is not an endpoint", where)
		}
	}
	for _, name := range pkg.Models.NamesOf(models...).List() {
		if !vocab.HasName(name) {
			t.Errorf("the report server does not know the name %q", name)
		}
	}

	enums := map[reflect.Type]bool{}
	for _, e := range pkg.Models.EnumTypes() {
		enums[e] = e.PkgPath() != pkgPath
	}
	for _, model := range answers {
		for _, path := range enumPaths(model, enums, nil) {
			enumAt(t, pkg, model, path)
		}
	}
	for e, reached := range enums {
		if !reached {
			t.Errorf("%s is in no answer", e)
		}
	}
}

// enumAt checks that a new value at path is reported.
func enumAt(t *testing.T, pkg *undocopt.Package, model reflect.Type, path []string) {
	t.Helper()
	var body any = "zzNew"
	for _, seg := range slices.Backward(path) {
		if seg == "[]" {
			body = []any{body}
		} else {
			body = map[string]any{seg: body}
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	v := reflect.New(model).Interface()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Errorf("%s: %s: %v", model, raw, err)

		return
	}
	undoc.ResetForTests()
	defer undoc.ResetForTests()
	var got []*undoc.Report
	stop, _ := undoc.Capture(func(r *undoc.Report) { got = append(got, r) })
	defer stop()
	undoc.Answer{
		Logger: slog.New(slog.DiscardHandler), Where: undoc.UnlistedEndpoint, Action: undoc.DecodedAsUnknown, Models: pkg.Models,
		Seen: func() undoc.SeenParts {
			return undoc.SeenParts{Client: pkg.Client, Attempt: 1, Status: 200, BodyType: model, Body: raw}
		},
	}.Values(v)
	want := strings.ReplaceAll(strings.Join(path, "."), ".[]", "[]")
	if len(got) != 1 || !strings.Contains(string(got[0].JSON()), `"path":"`+want+`"`) {
		t.Errorf("%s: a new value at %s gives %v", model, want, got)
	}
}

// enumPaths are the places of enums in t by its JSON tags. It marks the enums
// it meets.
func enumPaths(t reflect.Type, enums map[reflect.Type]bool, at []string) (out [][]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if _, ok := enums[t]; ok {
		enums[t] = true

		return [][]string{slices.Clone(at)}
	}
	switch t.Kind() {
	case reflect.Slice:
		return enumPaths(t.Elem(), enums, append(at, "[]"))
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			switch {
			case f.Anonymous && name == "":
				out = append(out, enumPaths(f.Type, enums, at)...)
			case name != "" && name != "-":
				out = append(out, enumPaths(f.Type, enums, append(at, name))...)
			}
		}
	default:
	}

	return out
}

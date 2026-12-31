package redact_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unsafe"
)

const module = "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"

// TestPrintedFields fills every exported type with values that can be told
// apart, prints it with fmt and slog, and fails for a field that shows its
// value and is not in shownFields. A field that holds an identifier of a
// person or an account, a secret or personal data does not belong there: hide
// it in the type's LogValue and Format. Any other field gets a line there, with
// its reason.
func TestPrintedFields(t *testing.T) {
	allowed := map[string]bool{}
	for reason, fields := range shownFields {
		for _, f := range fields {
			if allowed[f] {
				t.Errorf("%s is listed twice, the second time under %q", f, reason)
			}
			allowed[f] = true
		}
	}
	enums := enumTypes(t)
	shown := map[string]bool{}
	for _, typ := range exportedTypes {
		for field, how := range printed(typ, enums) {
			shown[field] = true
			if !allowed[field] {
				t.Errorf("%v shows the value of %s (%s)", typ, field, how)
			}
		}
	}
	for f := range allowed {
		if !shown[f] {
			t.Errorf("shownFields lists %s, which no type shows", f)
		}
	}
}

// TestExportedTypesListed keeps exportedTypes whole: a program cannot ask for
// the types of a package.
func TestExportedTypesListed(t *testing.T) {
	listed := map[string]bool{}
	for _, typ := range exportedTypes {
		listed[typeKey(typ)] = true
	}
	found := 0
	for _, pkg := range publicPackages(t) {
		p := parsePackage(t, filepath.Join("..", "..", pkg))
		var names []string
		for name := range p.structs {
			names = append(names, name)
		}
		for name := range p.lists {
			names = append(names, name)
		}
		for name, own := range p.texts {
			if own && !p.enums[name] {
				names = append(names, name)
			}
		}
		for _, name := range names {
			if !ast.IsExported(name) {
				continue
			}
			found++
			if key := nameKey(pkg, name); !listed[key] {
				t.Errorf("exportedTypes lacks %s", key)
			}
		}
	}
	if found != len(exportedTypes) {
		t.Errorf("exportedTypes has %d types, the packages %d", len(exportedTypes), found)
	}
}

// typeKey is a type's package, from the root of the module, and its name.
func typeKey(typ reflect.Type) string {
	pkg := strings.TrimPrefix(strings.TrimPrefix(typ.PkgPath(), module), "/")

	return nameKey(pkg, typ.Name())
}

// nameKey is the typeKey of the type name in the directory pkg.
func nameKey(pkg, name string) string {
	if pkg == "" || pkg == "." {
		pkg = "monobank"
	}

	return pkg + "." + name
}

// publicPackages are the directories of the packages that a user of the root
// module can import.
func publicPackages(t *testing.T) []string {
	t.Helper()
	root := filepath.Join("..", "..")
	var dirs []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if path != root {
			_, noModule := os.Stat(filepath.Join(path, "go.mod"))
			name := d.Name()
			if noModule == nil || name[0] == '.' || name == "internal" || name == "testdata" || name == "examples" {
				return filepath.SkipDir
			}
		}
		if files, _ := filepath.Glob(filepath.Join(path, "*.go")); len(files) > 0 {
			rel, err := filepath.Rel(root, path)
			dirs = append(dirs, filepath.ToSlash(rel))

			return err
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return dirs
}

// enumTypes are the types with constants of their own, by their typeKey: such
// a value is a word of the API.
func enumTypes(t *testing.T) map[string]bool {
	t.Helper()
	all := map[string]bool{}
	for _, pkg := range publicPackages(t) {
		for name := range parsePackage(t, filepath.Join("..", "..", pkg)).enums {
			all[nameKey(pkg, name)] = true
		}
	}

	return all
}

// marks fills values: every text, number and time is another one, and its
// field is known by what the value prints as. The field is named by the type
// that declares it.
type marks struct {
	enums map[string]bool
	n     int
	field map[string]string
}

func (m *marks) add(field string, texts ...string) {
	for _, s := range texts {
		m.field[s] = field
	}
}

func (m *marks) text(field string) string {
	m.n++
	s := fmt.Sprintf("Zq%dwvkjhgfdsaPOIUYT", 1000+m.n)
	m.add(field, s, fmt.Sprintf("%x", s), strings.Trim(fmt.Sprint([]byte(s)), "[]"))

	return s
}

func (m *marks) fill(v reflect.Value, field string, depth int) {
	const deepest = 9
	typ := v.Type()
	if depth > deepest || m.enums[typeKey(typ)] || typ == reflect.TypeFor[time.Duration]() {
		return
	}
	switch typ {
	case reflect.TypeFor[time.Time]():
		m.n++
		at := time.Date(2300+m.n, 3, 4, 5, 6, 7, 0, time.UTC)
		v.Set(reflect.ValueOf(at))
		m.add(field, at.Format(time.DateOnly))

		return
	case reflect.TypeFor[json.RawMessage]():
		v.SetBytes([]byte(`"` + m.text(field) + `"`))

		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(m.text(field))
	case reflect.Int, reflect.Int32, reflect.Int64:
		m.n++
		n := int64(715530000 + m.n)
		v.SetInt(n)
		m.add(field, fmt.Sprint(n), fmt.Sprintf("%x", n), fmt.Sprintf("%d.%02d", n/100, n%100))
	case reflect.Float64:
		m.n++
		x := float64(7155300+m.n) + 0.25
		v.SetFloat(x)
		m.add(field, fmt.Sprint(x), fmt.Sprintf("%.2f", x))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Pointer:
		if !ours(typ.Elem()) {
			return
		}
		p := reflect.New(typ.Elem())
		m.fill(p.Elem(), field, depth+1)
		v.Set(p)
	case reflect.Slice:
		if typ.Elem().Kind() == reflect.Uint8 {
			v.Set(reflect.ValueOf([]byte(m.text(field))).Convert(typ))

			return
		}
		s := reflect.MakeSlice(typ, 1, 1)
		m.fill(s.Index(0), field, depth+1)
		v.Set(s)
	case reflect.Map:
		k, e := reflect.New(typ.Key()).Elem(), reflect.New(typ.Elem()).Elem()
		m.fill(k, field, depth+1)
		m.fill(e, field, depth+1)
		v.Set(reflect.MakeMap(typ))
		v.SetMapIndex(k, e)
	case reflect.Interface:
		if typ.NumMethod() == 0 {
			v.Set(reflect.ValueOf(m.text(field)))
		}
	case reflect.Struct:
		if !ours(typ) {
			return
		}
		owner := typeKey(typ)
		if typ.Name() == "" {
			owner = field
		}
		for i := range typ.NumField() {
			f := v.Field(i)
			if !typ.Field(i).IsExported() {
				f = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
			}
			m.fill(f, owner+"."+typ.Field(i).Name, depth+1)
		}
	}
}

// ours reports whether the fields of typ are to be filled: a struct of another
// module, such as http.Client, is not.
func ours(typ reflect.Type) bool {
	return typ.Kind() != reflect.Struct || typ == reflect.TypeFor[time.Time]() ||
		typ.PkgPath() == "" || strings.HasPrefix(typ.PkgPath(), module)
}

// printed returns the fields of a value of type typ that show their value, and
// how the first of the prints that show it was made.
func printed(typ reflect.Type, enums map[string]bool) map[string]string {
	m := marks{enums: enums, field: map[string]string{}}
	p := reflect.New(typ)
	m.fill(p.Elem(), typeKey(typ), 0)
	v := p.Elem()

	shown := map[string]string{}
	look := func(how, out string) {
		for text, field := range m.field {
			if _, ok := shown[field]; !ok && strings.Contains(out, text) {
				shown[field] = how
			}
		}
	}
	verbs := []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d", "%t"}
	if pointerOnly[typeKey(typ)] {
		verbs = verbs[:6] // those that print the text of an error
	}
	values := []reflect.Value{p}
	if !pointerOnly[typeKey(typ)] && !hasLock(typ) {
		values = append(values, v)
	}
	for _, v := range values {
		list := reflect.MakeSlice(reflect.SliceOf(v.Type()), 1, 1)
		list.Index(0).Set(v)
		in := reflect.New(reflect.StructOf([]reflect.StructField{{Name: "V", Type: v.Type()}})).Elem()
		in.Field(0).Set(v)
		for where, value := range map[string]any{
			"": v.Interface(), "in a list, ": list.Interface(), "in a field, ": in.Interface(),
			"in a field any, ": struct{ V any }{v.Interface()},
		} {
			for _, verb := range verbs {
				look(where+verb, fmt.Sprintf(verb, value))
			}
			var b bytes.Buffer
			slog.New(slog.NewTextHandler(&b, nil)).Info("", "v", value)
			look(where+"slog text", b.String())
		}
		// Only alone: slog encodes what is inside of a value by its JSON.
		var b bytes.Buffer
		slog.New(slog.NewJSONHandler(&b, nil)).Info("", "v", v.Interface())
		look("slog JSON", b.String())
	}

	return shown
}

// pointerOnly are the errors that a user only has a pointer to, by their
// typeKey: the value is no error and does not print as one.
var pointerOnly = map[string]bool{
	"acquiring.APIError": true,
}

// hasLock reports whether a value of typ may not be copied, as go vet checks:
// only its pointer is printed.
func hasLock(typ reflect.Type) bool {
	if typ.Kind() != reflect.Struct {
		return false
	}
	if pkg := typ.PkgPath(); pkg == "sync" || pkg == "sync/atomic" {
		return true
	}
	for i := range typ.NumField() {
		if hasLock(typ.Field(i).Type) {
			return true
		}
	}

	return false
}

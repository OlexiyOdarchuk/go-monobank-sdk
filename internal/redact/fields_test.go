package redact_test

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"io"
	"io/fs"
	"log/slog"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unsafe"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vtopc/epoch"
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
	shown := map[string]bool{}
	for _, typ := range exportedTypes {
		for field, how := range printed(t, typ) {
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
			if own && !apiWords[nameKey(pkg, name)] {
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

// marks fills values: every text, number and time is another one, and its
// field is known by what the value prints as. The field is named by the type
// that declares it.
type marks struct {
	n        int
	field    map[string]string
	within   map[reflect.Type]int // the structs being filled
	failures []string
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

func (m *marks) time(field string) time.Time {
	m.n++
	at := time.Date(2300+m.n, 3, 4, 5, 6, 7, 0, time.UTC)
	m.add(field, at.Format(time.DateOnly))

	return at
}

// number returns a number of its own that fits in the bits of a kind.
func (m *marks) number(field string, bits int) int64 {
	m.n++
	n := int64(715530000 + m.n)
	if bits == 16 {
		n = int64(20000 + m.n)
	}
	m.add(field, fmt.Sprint(n), fmt.Sprintf("%x", n), fmt.Sprintf("%d.%02d", n/100, n%100))

	return n
}

// fail notes a field that cannot be filled: the test would say nothing of it.
func (m *marks) fail(field string, typ reflect.Type, why string) {
	m.failures = append(m.failures, fmt.Sprintf("%s, %v: %s", field, typ, why))
}

// fill gives v, which belongs to field, a value of its own. Every kind of
// field is filled, is listed as one to leave alone or is a failure.
func (m *marks) fill(v reflect.Value, field string) {
	typ := v.Type()
	if apiWords[typeKey(typ)] {
		return
	}
	switch typ {
	case reflect.TypeFor[time.Duration]():
		return // a setting
	case reflect.TypeFor[epoch.Seconds]():
		v.Field(0).Set(reflect.ValueOf(m.time(field)))

		return
	case reflect.TypeFor[url.URL]():
		v.Set(reflect.ValueOf(url.URL{Scheme: "https", Host: "h", Path: "/" + m.text(field)}))

		return
	case reflect.TypeFor[ecdsa.PrivateKey]():
		v.Set(reflect.ValueOf(ecdsa.PrivateKey{D: big.NewInt(m.number(field, 64))}))

		return
	case reflect.TypeFor[secp256k1.PrivateKey]():
		var key secp256k1.PrivateKey
		key.Key.SetInt(uint32(m.number(field, 32)))
		m.add(field, key.Key.String())
		v.Set(reflect.ValueOf(key))

		return
	case reflect.TypeFor[json.RawMessage]():
		v.SetBytes([]byte(`"` + m.text(field) + `"`))

		return
	case reflect.TypeFor[error]():
		v.Set(reflect.ValueOf(errors.New(m.text(field)))) //nolint:err113 // a text of its own

		return
	case reflect.TypeFor[fmt.Stringer]():
		v.Set(reflect.ValueOf(textStringer(m.text(field))))

		return
	}
	if at := reflect.TypeFor[time.Time](); v.Kind() == reflect.Struct && typ.ConvertibleTo(at) {
		v.Set(reflect.ValueOf(m.time(field)).Convert(typ))

		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(m.text(field))
	case reflect.Int16, reflect.Int32, reflect.Int, reflect.Int64:
		v.SetInt(m.number(field, typ.Bits()))
	case reflect.Uint16, reflect.Uint32, reflect.Uint, reflect.Uint64:
		v.SetUint(uint64(m.number(field, typ.Bits())))
	case reflect.Float32, reflect.Float64:
		m.n++
		x := float64(71553+m.n) + 0.25
		v.SetFloat(x)
		m.add(field, fmt.Sprint(x), fmt.Sprintf("%.2f", x))
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int8, reflect.Uint8, reflect.Func, reflect.Chan:
		// Too small to name anybody, or printed as an address.
	case reflect.Pointer:
		if m.leftAlone(typ.Elem(), field) || m.within[typ.Elem()] > 1 {
			return
		}
		p := reflect.New(typ.Elem())
		m.fill(p.Elem(), field)
		v.Set(p)
	case reflect.Slice, reflect.Array:
		m.fillList(v, field)
	case reflect.Map:
		k, e := reflect.New(typ.Key()).Elem(), reflect.New(typ.Elem()).Elem()
		m.fill(k, field)
		m.fill(e, field)
		v.Set(reflect.MakeMap(typ))
		v.SetMapIndex(k, e)
	case reflect.Interface:
		if typ.NumMethod() == 0 {
			v.Set(reflect.ValueOf(m.text(field)))
		} else if !unfilled[typ.String()] {
			m.fail(field, typ, "an interface that is not in unfilled")
		}
	case reflect.Struct:
		m.fillStruct(v, field)
	default:
		m.fail(field, typ, "a kind that fill does not know")
	}
}

func (m *marks) fillList(v reflect.Value, field string) {
	typ := v.Type()
	if typ.Elem().Kind() == reflect.Uint8 {
		s := m.text(field)
		if v.Kind() == reflect.Slice {
			v.Set(reflect.ValueOf([]byte(s)).Convert(typ))

			return
		}
		const least = 6 // the characters that differ
		if v.Len() < least {
			m.fail(field, typ, "too short to be told apart")

			return
		}
		s = s[:min(len(s), v.Len())]
		reflect.Copy(v, reflect.ValueOf([]byte(s)))
		m.add(field, s, fmt.Sprintf("%x", s), strings.Trim(fmt.Sprint([]byte(s)), "[]"))

		return
	}
	if v.Kind() == reflect.Slice {
		v.Set(reflect.MakeSlice(typ, 1, 1))
	}
	for i := range v.Len() {
		m.fill(v.Index(i), field)
	}
}

func (m *marks) fillStruct(v reflect.Value, field string) {
	typ := v.Type()
	if m.leftAlone(typ, field) {
		return
	}
	m.within[typ]++
	defer func() { m.within[typ]-- }()
	owner := typeKey(typ)
	if typ.Name() == "" {
		owner = field
	}
	for i := range typ.NumField() {
		f := v.Field(i)
		if !typ.Field(i).IsExported() {
			f = reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
		}
		m.fill(f, owner+"."+typ.Field(i).Name)
	}
}

// leftAlone reports whether typ is a struct of another module: those in
// unfilled stay as they are.
func (m *marks) leftAlone(typ reflect.Type, field string) bool {
	filled := []reflect.Type{
		reflect.TypeFor[time.Time](), reflect.TypeFor[epoch.Seconds](), reflect.TypeFor[url.URL](), reflect.TypeFor[ecdsa.PrivateKey](),
		reflect.TypeFor[secp256k1.PrivateKey](),
	}
	if typ.Kind() != reflect.Struct || slices.Contains(filled, typ) || typ.PkgPath() == "" || strings.HasPrefix(typ.PkgPath(), module) {
		return false
	}
	if !unfilled[typ.String()] {
		m.fail(field, typ, "a struct of another module that is not in unfilled")
	}

	return true
}

type textStringer string

func (s textStringer) String() string { return string(s) }

// printed returns the fields of a value of type typ that show their value, and
// how the first of the prints that show it was made.
func printed(t *testing.T, typ reflect.Type) map[string]string {
	t.Helper()
	m := marks{field: map[string]string{}, within: map[reflect.Type]int{}}
	p := reflect.New(typ)
	m.fill(p.Elem(), typeKey(typ))
	for _, f := range m.failures {
		t.Errorf("%v: %s", typ, f)
	}
	v := p.Elem()

	shown := map[string]string{}
	look := func(how, out string) {
		for text, field := range m.field {
			if _, ok := shown[field]; !ok && hasWord(out, text) {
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

// hasWord reports whether text is in out, and not in the middle of a longer
// number or of an address.
func hasWord(out, text string) bool {
	alone := func(c byte) bool { return !unicode.IsDigit(rune(c)) && (c < 'a' || c > 'f') }
	for from := 0; ; {
		i := strings.Index(out[from:], text)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(text)
		if len(text) > 8 || (start == 0 || alone(out[start-1])) && (end == len(out) || alone(out[end])) {
			return true
		}
		from = start + 1
	}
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

// everyKind has the kinds of fields that the types may get one day.
type everyKind struct {
	Hash  [32]byte
	Pair  [2]string
	Big   uint64
	Small int16
	Rate  float32
	Err   error
	Name  fmt.Stringer
	Word  ownWord
	Link  *url.URL
	Any   any
	Map   map[string]int
}

type ownWord string

const _ ownWord = "a constant does not make it a word of the API"

func TestPrintedKnowsEveryKind(t *testing.T) {
	typ := reflect.TypeFor[everyKind]()
	shown := printed(t, typ)
	for i := range typ.NumField() {
		if field := typeKey(typ) + "." + typ.Field(i).Name; shown[field] == "" {
			t.Errorf("%s is not seen", field)
		}
	}

	for _, unknown := range []any{
		struct{ X complex128 }{}, struct{ X [2]byte }{}, struct{ X io.Reader }{}, struct{ X big.Int }{}, struct{ X *big.Int }{},
	} {
		m := marks{field: map[string]string{}, within: map[reflect.Type]int{}}
		m.fill(reflect.New(reflect.TypeOf(unknown)).Elem(), "X")
		if len(m.failures) != 1 {
			t.Errorf("%T: failures %q, want one", unknown, m.failures)
		}
	}
}

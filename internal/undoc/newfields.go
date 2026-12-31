package undoc

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"
)

// looksEvery is how long after a look for new fields the next one is made in
// the answers of the same endpoint and model. A look reads the whole body
// again, which takes several times as long as decoding it. One look for each
// process would miss a field that the bank adds while the process runs.
const looksEvery = time.Hour

// lookKey is what the looks for new fields are counted by: an endpoint may
// answer with several models.
type lookKey struct {
	where  string
	model  reflect.Type
	models *Registry // that describes model
}

// NewFields reports the keys of body, a successful answer that was decoded into
// model, that model does not have: one report for each place and JSON type, at
// most four at once. The key itself may be data and is in no report; one whose
// value is null is passed over, as it has no type.
//
// It looks only when the application asked for the reports, by OnReport or
// Autoreport, and then at one answer in [looksEvery]. A body over 256 KiB is
// passed over.
func (a Answer) NewFields(model reflect.Type, body []byte) {
	Guard(a.Logger, func() { a.newFields(thisProcess(), model, body) })
}

func (a Answer) newFields(p process, model reflect.Type, body []byte) {
	if !looksAt(body) || !lookDue(lookKey{a.Where.String(), model, a.Models}, p.now, true) {
		return
	}
	s := a.Seen()
	news := 0
	for _, hit := range a.Models.newFields(body, model) {
		key := a.key(NewField, &s, hit.path.String(), hit.got.String())
		if passOver(p, key) {
			continue
		}
		a.publish(p, a.Models.NewField(a.Where, a.Action, s.Seen(), hit), key)
		if news++; news == maxValues {
			return
		}
	}
}

func looksAt(body []byte) bool { return len(body) > 0 && len(body) <= maxScan }

// Looks reports whether the process looks for new fields at all: the
// application asked for the reports, or a test captures them.
func Looks() bool {
	s := Current()

	return s.OnReport != nil || s.Autoreport || isCapturing()
}

// lookDue reports whether an answer of key is to be looked at now, and with
// take counts it as looked at. While a test captures the reports there is no
// limit.
func lookDue(key lookKey, now time.Time, take bool) bool {
	if !Looks() {
		return false
	}
	mu.Lock()
	defer mu.Unlock()
	last, ok := st.looks[key]
	if capturing == nil && ok && now.Sub(last) < looksEvery && !now.Before(last) {
		return false
	}
	if take {
		if st.looks == nil {
			st.looks = map[lookKey]time.Time{}
		}
		st.looks[key] = now
	}

	return true
}

// newFields are the places in body, of the model t, with a key that the model
// does not have, by the type of its value, each once.
func (r *Registry) newFields(body []byte, t reflect.Type) []FieldHit {
	f := fieldReader{dec: json.NewDecoder(bytes.NewReader(body))}
	f.dec.UseNumber()
	_ = f.value(r.schema(t), Path{}) // what came before an error counts

	return f.found
}

type fieldReader struct {
	dec   *json.Decoder
	found []FieldHit
}

// value reads one value of the schema n. What the model does not read by
// names is skipped: a map, whose keys are data, a value of any form, a decoder
// that the registry does not describe.
func (f *fieldReader) value(n *node, path Path) error {
	tok, err := f.dec.Token()
	if err != nil {
		return err
	}
	open, ok := tok.(json.Delim)
	switch {
	case !ok:
		return nil
	case open == '{' && n.kind == structNode && len(path.segs) < maxShapeDepth:
		return f.object(n, path)
	case open == '[' && n.kind == listNode && len(path.segs) < maxShapeDepth:
		for path = path.with(elemSeg); f.dec.More(); {
			if err := f.value(n.elem, path); err != nil {
				return err
			}
		}
		_, err := f.dec.Token()

		return err
	default:
		return skipRest(f.dec)
	}
}

func (f *fieldReader) object(n *node, path Path) error {
	for f.dec.More() {
		tok, err := f.dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		if i, ok := n.lookup(key); ok && !sensitiveKey(key) {
			if err := f.value(n.fields[i].node, path.with(n.fields[i].name)); err != nil {
				return err
			}

			continue
		} else if !ok && !n.isUnread(key) && !(len(path.segs) == 0 && isErrorKey(key)) {
			if err := f.unknown(key, path); err != nil {
				return err
			}

			continue
		}
		if err := f.skip(); err != nil {
			return err
		}
	}
	_, err := f.dec.Token()

	return err
}

// isErrorKey reports whether key belongs to the bank's error in a success. The
// SDK reads it in every answer, so it is not new, whatever its value.
func isErrorKey(key string) bool {
	return strings.EqualFold(key, "errCode") || strings.EqualFold(key, "errText")
}

// unknown reads the value of key, which the model does not have, in the object
// at path. A hidden field is always shown as a string.
func (f *fieldReader) unknown(key string, path Path) error {
	tok, err := f.dec.Token()
	if err != nil {
		return err
	}
	got := tokenType(tok)
	if got == Null {
		return nil
	}
	if sensitiveKey(key) {
		got = String
	}
	hit := newFieldHit(path, got)
	if !slices.ContainsFunc(f.found, func(h FieldHit) bool { return h.got == got && slices.Equal(h.path.segs, hit.path.segs) }) {
		f.found = append(f.found, hit)
	}
	if _, ok := tok.(json.Delim); ok {
		return skipRest(f.dec)
	}

	return nil
}

func (f *fieldReader) skip() error {
	tok, err := f.dec.Token()
	if _, ok := tok.(json.Delim); ok {
		return skipRest(f.dec)
	}

	return err
}

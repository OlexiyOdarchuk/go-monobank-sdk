package undoc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
)

// Delivery is a webhook delivery that a receiver looks at for undocumented
// behaviour. Make one only after the signature is verified: what an
// unsigned body holds is not the bank's, and must leave nothing behind here.
//
// Its methods look before the application gets the event, because the
// application may change it, and [Sighting.Serve] reports once the answer is
// known, because a report has it.
type Delivery struct {
	Where Where
	// Via is as for [Publish]; its KeysFromBank decides whether a report
	// may be sent.
	Via    Via
	Models *Registry
	Header http.Header
	// Model is the type Body decodes into.
	Model reflect.Type
	Body  []byte
}

// Sighting is what was seen in a [Delivery]. A nil one is nothing.
type Sighting struct {
	answer Answer
	parts  SeenParts
	// action is what the receiver did, by the status it answered; 0 for a
	// status that says nothing of what was seen.
	action func(status int) Action
	// news are the unknown values, and err the error of a body that does not
	// decode.
	news []found
	err  error
	// model is the type to look for new fields with, nil for no look.
	model reflect.Type
}

// Values looks for the values in v, what the body was decoded into, that
// their enums do not know, as [Answer.Values] does, and the body for keys
// that the type of v does not have, as [Answer.NewFields] does.
func (d Delivery) Values(v any) (s *Sighting) {
	Guard(nil, func() {
		a := d.answer(DecodedAsUnknown)
		p, model := thisProcess(), reflect.TypeOf(v)
		news, _ := a.look(p, v)
		// Counted as looked at only when it is: this one may not get its turn.
		fields := model != nil && looksAt(d.Body) && lookDue(lookKey{d.Where.String(), model, d.Models}, p.now, false)
		if len(news) == 0 && !fields {
			return
		}
		s = d.sighting(a, func(int) Action { return DecodedAsUnknown })
		s.news = news
		if fields {
			s.model = model
		}
	})

	return s
}

// UnknownType is a delivery of an event whose field "type" has a value the
// SDK does not know. done is what the receiver does with one it answers
// 200; no other answer is reported.
func (d Delivery) UnknownType(value string, done Action) (s *Sighting) {
	Guard(nil, func() {
		a, parts, path := d.answer(done), d.parts(), Path{[]string{"type"}}
		key := a.key(UnknownValue, &parts, path.String(), value)
		if strings.TrimSpace(value) == "" || passOver(thisProcess(), key) {
			return
		}
		s = d.sighting(a, func(status int) Action {
			if status != http.StatusOK {
				return 0
			}

			return done
		})
		s.news = []found{{enum: reflect.TypeFor[string](), path: path, value: value, key: key}}
	})

	return s
}

// Unparsed looks at a delivery the receiver could not read. It is nil when
// the body decodes: a field that is missing or null is no behaviour a report
// can describe, nor is one that is repeated while every copy has the right
// type. When a copy has another type, the report cannot tell which field
// differs, and its warn says so.
func (d Delivery) Unparsed() *Sighting {
	return d.unparsed(func(status int) Action {
		switch status {
		case http.StatusOK:
			return Answered200ToOnUnparsed
		case http.StatusBadRequest:
			return Answered400
		case http.StatusInternalServerError:
			return Answered500
		default:
			return 0
		}
	})
}

// Raw is [Delivery.Unparsed] for a receiver that gives the application the
// body as it came.
func (d Delivery) Raw() *Sighting {
	return d.unparsed(func(int) Action { return PassedRawToOnRequest })
}

func (d Delivery) unparsed(action func(status int) Action) (s *Sighting) {
	Guard(nil, func() {
		if err := json.Unmarshal(d.Body, reflect.New(d.Model).Interface()); err != nil {
			s = d.sighting(d.answer(0), action)
			s.err = err
		}
	})

	return s
}

func (d Delivery) answer(action Action) Answer {
	return Answer{Via: d.Via, Where: d.Where, Action: action, Models: d.Models, Seen: d.parts}
}

func (d Delivery) parts() SeenParts {
	return SeenParts{Header: d.Header, BodyType: d.Model, Body: d.Body}
}

// sighting copies what the application or net/http may change before the
// report is built.
func (d Delivery) sighting(a Answer, action func(status int) Action) *Sighting {
	d.Header, d.Body = d.Header.Clone(), bytes.Clone(d.Body)

	return &Sighting{answer: a, parts: d.parts(), action: action}
}

// Serve runs serve, which answers the delivery, and reports what was seen
// with the status it answered. The answer is not touched: serve gets w
// itself, or one that only notes the status. After a panic of serve there is
// no answer, and so no report.
func (s *Sighting) Serve(w http.ResponseWriter, serve func(http.ResponseWriter)) {
	if s == nil {
		serve(w)

		return
	}
	sw := &statusWriter{ResponseWriter: w}
	serve(sw)
	s.Answered(sw.status)
}

// Answered reports what was seen, for a receiver that knows the status it
// answers. It does not wait: the report is built and its warn logged in a
// goroutine, so that neither a large body nor a slow logger holds the answer
// back. One runs at a time. What is seen meanwhile is dropped, and reported
// when it comes again.
//
// While a test captures the reports they come before Answered returns.
func (s *Sighting) Answered(status int) {
	if s == nil || !slices.Contains(webhookAnswers, status) {
		return
	}
	action := s.action(status)
	if action == 0 {
		return
	}
	s.answer.Action, s.parts.Answer = action, status
	s.answer.Seen = func() SeenParts { return s.parts }
	if isCapturing() {
		s.report()

		return
	}
	select {
	case receiving <- struct{}{}:
		go func() {
			defer func() { <-receiving }()
			s.report()
		}()
	default:
	}
}

// receiving has a place for the one goroutine that reports for the
// receivers.
var receiving = make(chan struct{}, 1)

func (s *Sighting) report() {
	Guard(nil, func() {
		if s.err != nil {
			s.answer.unparsed(thisProcess(), s.err)

			return
		}
		if len(s.news) > 0 {
			s.answer.report(thisProcess(), s.news)
		}
		if s.model != nil {
			s.answer.newFields(thisProcess(), s.model, s.parts.Body)
		}
	})
}

// statusWriter notes the status of an answer.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}

	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// WaitForReceivers waits until no report of a receiver is being made. Only
// tests call it.
func WaitForReceivers() {
	for range cap(receiving) {
		receiving <- struct{}{}
	}
	for range cap(receiving) {
		<-receiving
	}
}

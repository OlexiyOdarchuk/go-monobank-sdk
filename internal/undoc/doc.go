// Package undoc builds reports of undocumented API behaviour: an enum
// value the SDK does not know, a body that does not decode into its
// model, a status or an error body the spec does not list, a field the
// model does not have.
//
// A report holds names and JSON types only. Its inputs are typed: a
// [Kind], a [Where], an [Action], a model's reflect.Type and the raw
// body, which only the shape writer reads, and which it turns into JSON
// types and the model's own JSON names. No function here takes a free
// string that ends up in a report; the one value a report may carry, an
// unknown enum value, is kept only when it is a plain short word. Every
// report can be checked by [Validate] against the vocabulary shared with
// monobank-rs and the report server; one that fails is never sent.
//
// A hook fills an [Answer] and calls one of its methods, which decides
// whether there is something to report, builds the report and gives it to
// [Publish], inside [Guard]. A behaviour the bank repeats is passed over
// before its report is built, when there is nothing to do for it now. Publish
// logs the warn and, when the application asked for it, starts a goroutine
// that sends the report and calls OnReport: at most two at a time, none
// otherwise.
//
// A webhook receiver fills a [Delivery] after it has verified the signature,
// and never before. The delivery is looked at before the application's
// function gets it, and reported when the answer to the bank is known.
//
// The process state is one per process, because a warn is given once per
// process: the [Settings] that the public package undocumented stores, the
// bounded sets of reports already warned about, sent and given to OnReport
// and of the behaviours reports were built for, under one mutex, and a flag
// that stops detection after a panic in report code or when a set is full. A
// [Registry] is a value its owner fills and keeps.
package undoc

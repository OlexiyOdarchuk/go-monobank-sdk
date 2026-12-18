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
// The package starts no goroutine and keeps no state besides the SDK's
// version, read once from the build: a [Registry] is a value its owner
// fills and keeps.
package undoc

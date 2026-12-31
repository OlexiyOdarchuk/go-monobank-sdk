package monobank

import "fmt"

// RowError says that one row of a list in an answer cannot be read and was left
// out. All the other rows are given, so a sum or a comparison made of them is
// not one of the whole list.
//
// A call that returns a list, or a page of one, returns the rows it could read
// together with an error that wraps a RowError for each of the others. An
// iterator yields a RowError by itself, with a zero value beside it, and goes
// on. So a loop that stops at any error misses nothing without knowing, and one
// that is to read the rest goes on after this one:
//
//	for tx, err := range cli.TransactionsRangeIter(ctx, account, from, to) {
//		var row *monobank.RowError
//		if errors.As(err, &row) {
//			log.Print(err) // the statement is not complete
//			continue
//		}
//		if err != nil {
//			return err
//		}
//		process(tx)
//	}
//
// A RowError stands for a row of the list that the call is about, not for one of
// a list inside a single object: an invoice of acquiring.Client.InvoiceStatus
// that lacks a refund comes beside an error in which [errors.As] finds none.
//
// [errors.As] finds a RowError only if nothing but such rows is missing. An
// error for which a call or an iterator ended before the end of the list does
// not match, also when rows were left out before it; its text then says so. A
// program that remembers how far it has read must not move that mark past a
// RowError as if the row had been read.
type RowError struct {
	// Index is the place of the row, from 0, in its list of the answer it came
	// in. An iterator reads many answers, and Index counts anew in each. Where an
	// answer has more than one list, Err names it.
	Index int
	// Err says which row it is, what is wrong with it and, where the field is
	// known, its name. Of what the row holds it has at most the ID of a payment,
	// an invoice or a subscription, by which to find it. It wraps the error of the
	// package for such rows, if the package has one.
	Err error
}

// Error implements error with the text of Err.
func (e *RowError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("monobank: row %d of the list cannot be read", e.Index+1)
	}

	return e.Err.Error()
}

// Unwrap returns Err.
func (e *RowError) Unwrap() error { return e.Err }

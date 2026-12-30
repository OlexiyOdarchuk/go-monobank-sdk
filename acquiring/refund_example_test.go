package acquiring_test

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func ExampleClient_CancelInvoicePartial() {
	ctx := context.Background()
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))

	// Load every attempt of this refund. Only one worker at a time may do
	// this for an invoice. Check the other refunds of the invoice in the
	// same way: an attempt of any of them that is in progress or unknown
	// blocks this one too. An entry with an ExtRef you do not know may be a
	// refund made by hand.
	attempts := []refundAttempt{
		{ExtRef: "refund-7-1", Refused: true}, // its own answer was a 400
		{ExtRef: "refund-7-2"},                // its answer was lost
	}
	invoice, err := cli.InvoiceStatus(ctx, "p2_4Lq8sXv2mT")
	if err != nil {
		log.Print("refund outcome unknown, check again later")
		return
	}
	state := refundState(attempts, invoice.CancelList)
	if state != refundMaySend {
		// Done, in progress, or unknown: send nothing. A person checks a
		// refund that stays unknown.
		fmt.Println(state)
		return
	}

	// Every earlier attempt failed. Store the new ExtRef with your ID of the
	// refund (7 here) before sending.
	out, err := cli.CancelInvoicePartial(ctx, &acquiring.PartialCancelRequest{
		InvoiceID: "p2_4Lq8sXv2mT", ExtRef: "refund-7-3", Amount: 1_500,
	})
	if err != nil {
		log.Print("store a 4xx other than 408 and 429 as refused, anything else as unknown")
		return
	}
	// Store the status with the attempt: failure counts as Refused.
	fmt.Println(out.Status)
}

// refundAttempt is your record of one request. Refused is set by the
// attempt's own answer (status failure, or a 4xx other than 408 and 429), or
// by a person who learned from the bank that the attempt failed. If they
// learned that it was done, mark the whole refund as done.
type refundAttempt struct {
	ExtRef  string
	Refused bool
}

const (
	refundDone    = "done"
	refundWait    = "in progress"
	refundMaySend = "a new attempt may be sent"
	refundUnknown = "unknown"
)

// refundState tells what the attempts of one refund came to.
func refundState(attempts []refundAttempt, cancelList []acquiring.CancelOp) string {
	state := refundMaySend
	for _, attempt := range attempts {
		sent, entries, failures := 0, 0, 0
		for _, other := range attempts {
			if other.ExtRef == attempt.ExtRef {
				sent++
			}
		}
		for _, op := range cancelList {
			if op.ExtRef != attempt.ExtRef {
				continue
			}
			entries++
			switch op.Status {
			case acquiring.StatusSuccess:
				return refundDone
			case acquiring.StatusProcessing:
				state = refundWait
			case acquiring.StatusFailure:
				failures++
			}
		}
		// An entry of an ExtRef sent twice may be of either attempt.
		failed := entries == failures && (attempt.Refused || entries > 0 && sent == 1)
		if !failed && state == refundMaySend {
			state = refundUnknown
		}
	}

	return state
}

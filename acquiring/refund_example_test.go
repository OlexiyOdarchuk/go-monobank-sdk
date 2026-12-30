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

	// Load every attempt of this refund, not only the last. Only one worker
	// at a time may do this for an invoice. Check the other refunds of the
	// invoice in the same way: an unknown attempt of any of them blocks
	// this one too.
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
	if state != refundFailed {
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
	fmt.Println(out.Status)
}

// refundAttempt is your record of one request. Refused is set only by the
// attempt's own 4xx other than 408 and 429.
type refundAttempt struct {
	ExtRef  string
	Refused bool
}

const (
	refundDone    = "done"
	refundWait    = "in progress"
	refundFailed  = "failed" // a new attempt is allowed
	refundUnknown = "unknown"
)

// refundState tells what the attempts of one refund came to.
func refundState(attempts []refundAttempt, cancelList []acquiring.CancelOp) string {
	state := refundFailed
	for _, attempt := range attempts {
		entries, failures := 0, 0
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
		failed := entries == failures && (entries > 0 || attempt.Refused)
		if !failed && state == refundFailed {
			state = refundUnknown
		}
	}

	return state
}

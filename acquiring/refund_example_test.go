package acquiring_test

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

func ExampleClient_CancelInvoicePartial() {
	cli := acquiring.New(os.Getenv("MONO_ACQUIRING_TOKEN"))
	// Load the original refund record. Only the worker that atomically
	// marked it as attempted for the first time may send the request.
	refund := &acquiring.PartialCancelRequest{
		InvoiceID: "p2_4Lq8sXv2mT", ExtRef: "refund-order-42-1", Amount: 1_500,
	}
	firstAttempt := false // a previous attempt lost its response
	statuses, err := sendOrCheckRefund(context.Background(), cli, refund, firstAttempt)
	if err != nil || len(statuses) == 0 {
		log.Print("refund outcome unknown, check again later")
		return
	}
	// An earlier failure can coexist with a later success. Even if all
	// visible entries failed, an attempt may still be missing.
	fmt.Println(statuses)
}

func sendOrCheckRefund(ctx context.Context, cli *acquiring.Client, refund *acquiring.PartialCancelRequest, firstAttempt bool) ([]acquiring.ProcessingStatus, error) {
	if firstAttempt {
		out, err := cli.CancelInvoicePartial(ctx, refund)
		if err != nil {
			return nil, err
		}
		return []acquiring.ProcessingStatus{out.Status}, nil
	}
	invoice, err := cli.InvoiceStatus(ctx, refund.InvoiceID)
	if err != nil {
		return nil, err
	}
	var statuses []acquiring.ProcessingStatus
	for _, op := range invoice.CancelList {
		if op.ExtRef == refund.ExtRef {
			statuses = append(statuses, op.Status)
		}
	}
	return statuses, nil
}

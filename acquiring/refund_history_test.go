package acquiring_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/acquiring"
)

// The expected states are rule 3 of "Unknown outcomes" in the package
// documentation.
func TestRefundExample(t *testing.T) {
	op := func(ref string, status acquiring.ProcessingStatus) acquiring.CancelOp {
		return acquiring.CancelOp{ExtRef: ref, Status: status}
	}
	const (
		success    = acquiring.StatusSuccess
		processing = acquiring.StatusProcessing
		failure    = acquiring.StatusFailure
	)
	refused, lost := refundAttempt{ExtRef: "r-1", Refused: true}, refundAttempt{ExtRef: "r-2"}
	for _, tc := range []struct {
		name     string
		attempts []refundAttempt
		list     []acquiring.CancelOp
		want     string
	}{
		{"no attempt yet", nil, nil, refundMaySend},
		{"refused", []refundAttempt{refused}, nil, refundMaySend},
		{"lost, not listed", []refundAttempt{lost}, nil, refundUnknown},
		{"lost, another refund listed", []refundAttempt{lost}, []acquiring.CancelOp{op("other", success)}, refundUnknown},
		{"lost, then listed as failed", []refundAttempt{lost}, []acquiring.CancelOp{op("r-2", failure)}, refundMaySend},
		// The failed entry is of the refused attempt and says nothing about
		// the lost one.
		{"refused and listed, then lost", []refundAttempt{refused, lost}, []acquiring.CancelOp{op("r-1", failure)}, refundUnknown},
		{"refused, then listed as failed", []refundAttempt{refused, lost}, []acquiring.CancelOp{op("r-2", failure)}, refundMaySend},
		{"earlier attempt done", []refundAttempt{{ExtRef: "r-0"}, lost}, []acquiring.CancelOp{op("r-2", failure), op("r-0", success)}, refundDone},
		{"later attempt done", []refundAttempt{refused, lost}, []acquiring.CancelOp{op("r-2", success)}, refundDone},
		{"in progress", []refundAttempt{refused, lost}, []acquiring.CancelOp{op("r-2", processing)}, refundWait},
		{"one in progress, one lost", []refundAttempt{{ExtRef: "r-0"}, lost}, []acquiring.CancelOp{op("r-2", processing)}, refundWait},
		// Two attempts sent with one ExtRef: the entry may be of either.
		{"one ExtRef for both, one failed entry", []refundAttempt{{ExtRef: "r", Refused: true}, {ExtRef: "r"}},
			[]acquiring.CancelOp{op("r", failure)}, refundUnknown},
		{"one in progress, then one done", []refundAttempt{{ExtRef: "r-0"}, lost},
			[]acquiring.CancelOp{op("r-0", processing), op("r-2", success)}, refundDone},
		{"refused, listed with an unknown status", []refundAttempt{refused}, []acquiring.CancelOp{op("r-1", "new-status")}, refundUnknown},
		{"a status the SDK does not know", []refundAttempt{lost}, []acquiring.CancelOp{op("r-2", "new-status")}, refundUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, refundState(tc.attempts, tc.list))
		})
	}
}

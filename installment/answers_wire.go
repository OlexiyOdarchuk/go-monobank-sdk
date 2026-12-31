package installment

import (
	"encoding/json"
	"errors"
	"fmt"

	monobank "github.com/OlexiyOdarchuk/go-monobank-sdk/v2"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/jsonfield"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/lenient"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/rowerr"
)

// The types of this file read the answers in which an odd field that the call
// is not made for must not cost the caller the rest. They are private because
// an UnmarshalJSON of an exported type would be promoted into every struct
// that embeds it.

// answerWire is a type that reads the answer of an exported one, which model
// gives: the reports of undocumented behaviour are about that one, because it
// has the enums.
type answerWire interface{ model() any }

// soft is a field read as a T, zero when it is something else.
type soft[T any] struct {
	v   T
	odd bool // it is neither null nor a T
}

// UnmarshalJSON never fails.
func (s *soft[T]) UnmarshalJSON(data []byte) error {
	*s = soft[T]{}
	var v T
	if json.Unmarshal(data, &v) != nil {
		s.odd = true
	} else {
		s.v = v
	}

	return nil
}

// stateWire reads an [OrderStateInfo].
type stateWire struct {
	OrderStateInfo
	SubState soft[string] `json:"order_sub_state"`
	Text     soft[string] `json:"message"`
}

func (w *stateWire) info() *OrderStateInfo {
	info := w.OrderStateInfo
	info.OrderSubState, info.Message = OrderSubState(w.SubState.v), w.Text.v

	return &info
}

func (w *stateWire) model() any { return w.info() }

// createdOrder reads a [CreateOrderResponse].
type createdOrder struct {
	OrderID string       `json:"order_id"`
	Message lenient.Text `json:"message"` // says why there is no order_id
}

func (a *createdOrder) readPart(body []byte) { a.OrderID = jsonfield.TextBefore(body, "order_id") }

// createdCart reads a [QRCartIdentifierResponse].
type createdCart struct {
	ID string `json:"id"`
}

func (a *createdCart) readPart(body []byte) { a.ID = jsonfield.TextBefore(body, "id") }

// returnWire reads a [ReturnResponse].
type returnWire struct {
	Status  lenient.Text `json:"status"`
	Message lenient.Text `json:"message"` // says why the status is not OK
}

// clientWire reads a [ClientInfo].
type clientWire struct {
	FirstName  lenient.Text `json:"first_name"`
	LastName   lenient.Text `json:"last_name"`
	MiddleName lenient.Text `json:"middle_name"`
	INN        lenient.Text `json:"inn"`
}

func (w *clientWire) info() *ClientInfo {
	if w == nil {
		return nil
	}

	return &ClientInfo{
		FirstName: string(w.FirstName), LastName: string(w.LastName), MiddleName: string(w.MiddleName), INN: string(w.INN),
	}
}

// sum is an amount of a row, which is left out when it has none.
type sum struct {
	money Money
	came  bool
	err   error
}

// UnmarshalJSON never fails.
func (s *sum) UnmarshalJSON(data []byte) error {
	*s = sum{}
	if string(data) != "null" {
		s.came = true
		s.err = s.money.UnmarshalJSON(data)
	}

	return nil
}

// lost is the error of the amount called name, nil if it could be read.
func (s *sum) lost(name string) error {
	switch {
	case !s.came:
		return errors.New("no " + name)
	case s.err != nil:
		return fmt.Errorf("%s: %w", name, s.err)
	default:
		return nil
	}
}

// lostRows collects the errors of the rows that were left out of a result.
type lostRows struct {
	path    string // of the first one
	missing bool   // what is at path did not come
	rows    []*monobank.RowError
	// more is for a list that is lost as a whole.
	more error
}

func (l *lostRows) add(i int, path string, missing bool, err error) {
	if l.path == "" {
		l.path, l.missing = path, missing
	}
	l.rows = append(l.rows, &monobank.RowError{Index: i, Err: jsonfield.Unusable(fmt.Errorf("%w: %w", ErrIncompleteResponse, err))})
}

func (l *lostRows) err() error {
	more := l.more
	if more != nil {
		more = rowerr.At(jsonfield.Unusable(more), l.path, l.missing)
	}

	return rowerr.End(rowerr.JoinAt(l.rows, ErrIncompleteResponse.Error()+": ", l.path, l.missing), more)
}

// reportWire reads a [DailyReportResponse].
type reportWire struct {
	Orders []rowerr.Row[reportOrderWire] `json:"orders"`
}

type reportOrderWire struct {
	OrderID            lenient.Text      `json:"order_id"`
	InvoiceNumber      lenient.Text      `json:"invoice_number"`
	OrderDate          lenient.Text      `json:"order_date"`
	PayParts           soft[letterCount] `json:"pay_parts"`
	CommissionPercent  soft[percent]     `json:"commission_percent"`
	TotalSum           sum               `json:"total_sum"`
	TransferredSum     sum               `json:"transferred_sum"`
	Commission         sum               `json:"commission"`
	OperationTimestamp lenient.Text      `json:"operation_timestamp"`
	ODBContractNumber  lenient.Text      `json:"odb_contract_number"`
}

func (w *reportOrderWire) order() ReportOrder {
	return ReportOrder{
		OrderID: string(w.OrderID), InvoiceNumber: string(w.InvoiceNumber), OrderDate: string(w.OrderDate),
		PayParts: int(w.PayParts.v), CommissionPercent: float64(w.CommissionPercent.v),
		TotalSum: w.TotalSum.money, TransferredSum: w.TransferredSum.money, Commission: w.Commission.money,
		OperationTimestamp: string(w.OperationTimestamp), ODBContractNumber: string(w.ODBContractNumber),
	}
}

// lacks says what the operation cannot do without and does not have, nil if it
// has all: its id and its three amounts. field is where.
func (w *reportOrderWire) lacks() (field string, missing bool, err error) {
	if isBlank(string(w.OrderID)) {
		return ".order_id", true, errors.New("no order_id")
	}
	for _, amount := range []struct {
		name string
		sum  *sum
	}{{"total_sum", &w.TotalSum}, {"transferred_sum", &w.TransferredSum}, {"commission", &w.Commission}} {
		if err := amount.sum.lost(amount.name); err != nil {
			return "." + amount.name, !amount.sum.came, err
		}
	}

	return "", false, nil
}

// read returns the operations that lack nothing.
func (w *reportWire) read() ([]ReportOrder, lostRows) {
	var lost lostRows
	orders := make([]ReportOrder, 0, len(w.Orders))
	for i, row := range w.Orders {
		field, missing, err := "", false, row.Err
		if err == nil {
			field, missing, err = row.Value.lacks()
		}
		if err != nil {
			lost.add(i, "orders[]"+field, missing, fmt.Errorf("operation %d: %w", i+1, err))

			continue
		}
		orders = append(orders, row.Value.order())
	}

	return orders, lost
}

// orderWire reads an [OrderShortInfo].
type orderWire struct {
	TotalSum        Money                           `json:"total_sum"`
	Source          lenient.Text                    `json:"source"`
	InvoiceNumber   lenient.Text                    `json:"invoice_number"`
	InvoiceDate     lenient.Text                    `json:"invoice_date"`
	PointID         lenient.Text                    `json:"point_id"`
	StoreOrderID    lenient.Text                    `json:"store_order_id"`
	CreateTimestamp lenient.Text                    `json:"create_timestamp"`
	ReverseList     soft[[]rowerr.Row[reverseWire]] `json:"reverse_list"`
	MaskedCard      lenient.Text                    `json:"maskedCard"`
	IBAN            lenient.Text                    `json:"iban"`
}

type reverseWire struct {
	Sum       sum          `json:"sum"`
	Timestamp lenient.Text `json:"timestamp"`
}

// read returns the order with the returns whose amount could be read.
func (w *orderWire) read() (*OrderShortInfo, lostRows) {
	info := &OrderShortInfo{
		TotalSum: w.TotalSum, Source: InvoiceSource(w.Source), InvoiceNumber: string(w.InvoiceNumber),
		InvoiceDate: string(w.InvoiceDate), PointID: string(w.PointID), StoreOrderID: string(w.StoreOrderID),
		CreateTimestamp: string(w.CreateTimestamp), MaskedCard: string(w.MaskedCard), IBAN: string(w.IBAN),
	}
	var lost lostRows
	if w.ReverseList.odd {
		lost.path, lost.more = "reverse_list", fmt.Errorf("%w: reverse_list is not a list", ErrIncompleteResponse)
	}
	if w.ReverseList.v != nil {
		info.ReverseList = make([]Reverse, 0, len(w.ReverseList.v))
	}
	for i, r := range w.ReverseList.v {
		if r.Err != nil {
			lost.add(i, "reverse_list[]", false, fmt.Errorf("return %d: %w", i+1, r.Err))

			continue
		}
		if err := r.Value.Sum.lost("sum"); err != nil {
			lost.add(i, "reverse_list[].sum", !r.Value.Sum.came, fmt.Errorf("return %d: %w", i+1, err))

			continue
		}
		info.ReverseList = append(info.ReverseList, Reverse{Sum: r.Value.Sum.money, Timestamp: string(r.Value.Timestamp)})
	}

	return info, lost
}

func (w *orderWire) model() any {
	info, _ := w.read()

	return info
}

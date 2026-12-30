package acquiring

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
)

// Basket-validation errors. Match the cause with errors.Is. The text
// names the field that is wrong and, when a [Basket] builder found it,
// the position of the line, counted from 0 as in BasketOrder[i]. It
// never holds the name of the line or one of its numbers: a name can
// be personal data, and a caller who holds the numbers has no use for
// them in a log.
var (
	// ErrBasketName indicates a basket line with an empty or blank Name.
	ErrBasketName = errors.New("acquiring: basket item name is required")
	// ErrBasketCode indicates a basket line with an empty or blank Code. This
	// is the single most common acquiring mistake: fiscalization
	// silently fails downstream when code is missing, so it is
	// rejected up front.
	ErrBasketCode = errors.New("acquiring: basket item code is required")
	// ErrBasketQty indicates a non-positive Qty.
	ErrBasketQty = errors.New("acquiring: basket item qty must be > 0")
	// ErrBasketSum indicates a negative per-unit Sum. A zero Sum (for
	// example, a free gift line) is accepted: the docs only require the
	// field, without a lower bound.
	ErrBasketSum = errors.New("acquiring: basket item sum must not be negative")
	// ErrBasketTotal indicates a line Total that is not Qty*Sum rounded
	// to a whole minor unit (down or up), or, from [Basket.Build], line
	// totals that do not add up to the invoice amount.
	ErrBasketTotal = errors.New("acquiring: basket item total must equal qty*sum")
	// ErrBasketEmpty indicates a [Basket.Build] of a basket without lines.
	ErrBasketEmpty = errors.New("acquiring: basket has no items")
	// ErrBasketOverflow indicates a line whose Qty*Sum, or a basket
	// whose sum of line totals, does not fit in int64 minor units.
	ErrBasketOverflow = errors.New("acquiring: basket total overflows int64")
)

// lineTotal returns Qty*Sum in minor units rounded down (lo), rounded
// up (hi) and rounded half-up (rounded). ok is false when qty is not a
// positive finite number, sum is negative, or hi does not fit in int64.
//
// Qty is read as the shortest decimal that round-trips to the same
// float64, the form encoding/json sends: 0.285 is 0.285, not the
// binary 0.28499999999999998. The product is exact, so half-way cases
// (0.285 kg at 100 kopecks) round up the way a person would.
func lineTotal(qty float64, sum int64) (lo, hi, rounded int64, ok bool) {
	if !(qty > 0) || math.IsInf(qty, 0) || sum < 0 {
		return 0, 0, 0, false
	}
	q, ok := new(big.Rat).SetString(strconv.FormatFloat(qty, 'g', -1, 64))
	if !ok {
		return 0, 0, 0, false
	}
	q.Mul(q, new(big.Rat).SetInt64(sum))
	floor, rem := new(big.Int).QuoRem(q.Num(), q.Denom(), new(big.Int))
	ceil := new(big.Int).Set(floor)
	if rem.Sign() != 0 {
		ceil.Add(ceil, big.NewInt(1))
	}
	if !ceil.IsInt64() {
		return 0, 0, 0, false
	}
	lo, hi = floor.Int64(), ceil.Int64()
	if rem.Lsh(rem, 1).Cmp(q.Denom()) >= 0 {
		return lo, hi, hi, true
	}

	return lo, hi, lo, true
}

// Validate checks a single [BasketItem]: Name and Code are present
// (both required by the docs; code is needed for fiscalization), Qty
// is positive, Sum is not negative, Qty*Sum fits in int64
// ([ErrBasketOverflow]), and — when Total is set — Total equals
// Qty*Sum, following the docs' example (qty=2, sum=2100, total=4200).
// For a fractional product the docs state no rounding rule, so Total
// may be rounded down or up. A zero Total is treated as "not
// specified" and is not cross-checked (use [BasketItem.Filled] to
// populate it). Returns nil when the item is acceptable. A line on its
// own has no position, so the error is the sentinel, or the sentinel
// with the reason; [Basket.Add] and [Basket.AddItem] add the position.
func (it BasketItem) Validate() error {
	if blankID(it.Name) {
		return ErrBasketName
	}
	if blankID(it.Code) {
		return ErrBasketCode
	}
	if math.IsNaN(it.Qty) || math.IsInf(it.Qty, 0) {
		return fmt.Errorf("%w: qty is not a finite number", ErrBasketQty)
	}
	if it.Qty <= 0 {
		return ErrBasketQty
	}
	if it.Sum < 0 {
		return ErrBasketSum
	}
	lo, hi, _, ok := lineTotal(it.Qty, it.Sum)
	if !ok {
		return fmt.Errorf("%w: qty*sum of the line", ErrBasketOverflow)
	}
	if it.Total != 0 && it.Total != lo && it.Total != hi {
		if lo != hi {
			return fmt.Errorf("%w: a fractional product may be rounded down or up", ErrBasketTotal)
		}

		return ErrBasketTotal
	}
	return nil
}

// Filled returns a copy of the item with Total set to Qty*Sum, rounded
// half-up, when it was left at zero. Handy right before sending so the
// wire payload always carries an explicit, consistent Total. An item
// whose Qty or Sum is invalid, or whose product does not fit in int64,
// is returned unchanged; [BasketItem.Validate] reports why.
func (it BasketItem) Filled() BasketItem {
	if it.Total == 0 {
		if _, _, rounded, ok := lineTotal(it.Qty, it.Sum); ok {
			it.Total = rounded
		}
	}
	return it
}

// NewBasketItem builds a validated [BasketItem] from the four fields
// Mono always requires — name, code, qty, and per-unit sum (in minor
// units) — computing Total as qty*sum rounded half-up (see
// [BasketItem.Filled]). Use [BasketOption]
// values for the optional fiscalization metadata (unit, barcode,
// tax, ...). It returns an error instead of a half-built item when a
// required field is missing or invalid (see [BasketItem.Validate]).
//
//	it, err := acquiring.NewBasketItem("Кава", "SKU-1", 2, money.UAH(45).Minor,
//	    acquiring.WithUnit("шт."), acquiring.WithBasketTax(20))
func NewBasketItem(name, code string, qty float64, unitSum int64, opts ...BasketOption) (BasketItem, error) {
	it := BasketItem{Name: name, Code: code, Qty: qty, Sum: unitSum}
	for _, o := range opts {
		o(&it)
	}
	it = it.Filled()
	if err := it.Validate(); err != nil {
		return BasketItem{}, err
	}
	return it, nil
}

// BasketOption sets an optional field on a [BasketItem] built via
// [NewBasketItem] or [Basket.Add].
type BasketOption func(*BasketItem)

// WithUnit sets the unit label (for example "шт.", "кг").
func WithUnit(unit string) BasketOption { return func(it *BasketItem) { it.Unit = unit } }

// WithIcon sets the product image URL.
func WithIcon(url string) BasketOption { return func(it *BasketItem) { it.Icon = url } }

// WithBarcode sets the product barcode.
func WithBarcode(code string) BasketOption { return func(it *BasketItem) { it.Barcode = code } }

// WithUKTZED sets the UKT ZED classification code.
func WithUKTZED(code string) BasketOption { return func(it *BasketItem) { it.UKTZED = code } }

// WithBasketTax sets the fiscal tax-rate codes (from the Checkbox
// portal) for the line. The spec makes tax mandatory for Вчасно.Каса
// and optional for Checkbox. On a terminal with payment splitting it is
// mandatory for the lines of split receivers that have Вчасно.Каса
// connected and optional for the other lines. The spec also says tax
// rates are not applied for now with the "API для податкової" cash
// register. [BasketItem.Validate] does not check any of this.
func WithBasketTax(tax ...int) BasketOption { return func(it *BasketItem) { it.Tax = tax } }

// WithBasketHeader sets the fiscalization header text shown before
// the product name.
func WithBasketHeader(s string) BasketOption { return func(it *BasketItem) { it.Header = s } }

// WithBasketFooter sets the fiscalization footer text shown after
// the product name.
func WithBasketFooter(s string) BasketOption { return func(it *BasketItem) { it.Footer = s } }

// WithBasketDiscounts attaches line-level discounts/surcharges.
func WithBasketDiscounts(d ...Adjustment) BasketOption {
	return func(it *BasketItem) { it.Discounts = d }
}

// Basket accumulates validated [BasketItem]s for a
// [MerchantPaymInfo.BasketOrder]. It collects items and surfaces the
// first validation failure, so call sites can chain Add and check
// once at the end. The zero value is ready to use; prefer
// [NewBasket] for clarity.
type Basket struct {
	items []BasketItem
	err   error
}

// NewBasket returns an empty [Basket].
func NewBasket() *Basket { return &Basket{} }

// Add appends a fully-formed item, validating it first. If the item
// is invalid, the error is retained and returned by [Basket.Items]
// / [Basket.Build]; subsequent Adds are ignored (first error wins),
// mirroring the strings.Builder / bufio.Scanner error idiom. The text
// of the error ends with the position of the item, from 0.
func (b *Basket) Add(it BasketItem) *Basket {
	if b.err != nil {
		return b
	}
	it = it.Filled()
	if err := it.Validate(); err != nil {
		b.err = b.atNextPosition(err)
		return b
	}

	return b.push(&it)
}

// atNextPosition adds to the error of a line the position the line would
// take, from 0 as in BasketOrder[i]. Validate cannot say it: a line on
// its own has none.
func (b *Basket) atNextPosition(err error) error {
	return fmt.Errorf("%w (item %d)", err, len(b.items))
}

// push appends a validated item unless it would take the basket's
// total past int64, so [Basket.Total] cannot wrap. A validated Total
// is never negative.
func (b *Basket) push(it *BasketItem) *Basket {
	if it.Total > math.MaxInt64-b.Total() {
		b.err = b.atNextPosition(ErrBasketOverflow)

		return b
	}
	b.items = append(b.items, *it)

	return b
}

// AddItem is the shorthand for Add(NewBasketItem(...)). It applies
// the same required-field rules and option set.
func (b *Basket) AddItem(name, code string, qty float64, unitSum int64, opts ...BasketOption) *Basket {
	if b.err != nil {
		return b
	}
	it, err := NewBasketItem(name, code, qty, unitSum, opts...)
	if err != nil {
		b.err = b.atNextPosition(err)
		return b
	}

	return b.push(&it)
}

// Total returns the sum of every line's Total in minor units. It is
// meaningful only once the basket is error-free; on a basket that
// already holds an error it returns the partial total accumulated so
// far. It cannot overflow: an item that would take it past int64 is
// refused with [ErrBasketOverflow].
func (b *Basket) Total() int64 {
	var sum int64
	for _, it := range b.items {
		sum += it.Total
	}
	return sum
}

// hasDiscounts reports whether any accepted line carries discounts or
// surcharges.
func (b *Basket) hasDiscounts() bool {
	for _, it := range b.items {
		if len(it.Discounts) > 0 {
			return true
		}
	}

	return false
}

// Len returns the number of accepted items.
func (b *Basket) Len() int { return len(b.items) }

// Err returns the first validation error encountered, or nil.
func (b *Basket) Err() error { return b.err }

// Items returns the accumulated items, or the first validation
// error. The returned slice is a copy — callers may mutate it freely.
func (b *Basket) Items() ([]BasketItem, error) {
	if b.err != nil {
		return nil, b.err
	}
	out := make([]BasketItem, len(b.items))
	copy(out, b.items)
	return out, nil
}

// Build checks that the basket's line totals add up to wantTotal (the
// invoice Amount) and returns the items. Pass wantTotal = 0 to skip
// the cross-check and just return the items. A basket without lines is
// [ErrBasketEmpty].
//
// The cross-check is a local sanity check, not a rule the docs state:
// the docs only show amount = total in their single-item example. It
// is skipped automatically when any line carries Discounts, because a
// discount or surcharge legitimately moves the charge away from the
// sum of line totals. Basket-wide discounts
// ([MerchantPaymInfo.Discounts]) are not visible to the Basket — pass
// wantTotal = 0 when you use them.
func (b *Basket) Build(wantTotal int64) ([]BasketItem, error) {
	if b.err != nil {
		return nil, b.err
	}
	if wantTotal != 0 && !b.hasDiscounts() {
		if got := b.Total(); got != wantTotal {
			return nil, fmt.Errorf("%w: the line totals do not add up to the invoice amount", ErrBasketTotal)
		}
	}
	if len(b.items) == 0 {
		return nil, ErrBasketEmpty
	}

	return b.Items()
}

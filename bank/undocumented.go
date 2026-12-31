package bank

import (
	"encoding/json"
	"reflect"
	"sync"

	"github.com/vtopc/epoch"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/ccy"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undoc"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/undocopt"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/money"
)

const baseURL = "https://api.monobank.ua"

// init installs the accessors for the other packages: package undocopt
// cannot import this one.
func init() { //nolint:gochecknoinits // see above
	undocopt.BankKeys = func(keys any) (undoc.Options, bool) {
		c, ok := keys.(*Client)
		if !ok || c == nil {
			return 0, false
		}

		return undocopt.Changed(&c.c, baseURL), true
	}
	undocopt.BankModels = describe
}

// undocumented is what the package knows of its answers, for the reports of
// undocumented API behaviour.
var undocumented = sync.OnceValue(func() *undocopt.Package {
	r := undoc.NewRegistry()
	describe(r)

	return &undocopt.Package{Client: undoc.ClientBank, BaseURL: baseURL, Models: r}
})

// describe describes the package's types that answers have.
func describe(r *undoc.Registry) {
	undoc.Enum(r, Black, White, Platinum, Iron, FOP, Yellow, EAid, Rebuilding, ATB, MadeInUkraine, Diia)
	undoc.Enum(r, CashbackNone, CashbackUAH, CashbackMiles)
	r.Keys(reflect.TypeFor[Rate](), reflect.TypeFor[rateModel]())
	r.Keys(reflect.TypeFor[Account](), reflect.TypeFor[Account]())
	r.Keys(reflect.TypeFor[Jar](), reflect.TypeFor[Jar]())
	r.Keys(reflect.TypeFor[ManagedClient](), reflect.TypeFor[managedClientModel]())
	r.Keys(reflect.TypeFor[Transaction](), reflect.TypeFor[transactionModel]())
	// The identity data that the same endpoint gives with other permissions.
	r.Unread(reflect.TypeFor[ClientInfo](), "fName", "lName", "mName", "birthDay", "gender", "inn", "documentType",
		"passportNumber", "passportSeries", "addressOfBirth", "addressOfRegistration", "phoneNumber", "email")
	r.ReadsLike(reflect.TypeFor[currency.Code](), reflect.TypeFor[ccy.CodeOrText]())
	r.Leaf(reflect.TypeFor[money.Money](), undoc.Integer)
	r.Leaf(reflect.TypeFor[epoch.Seconds](), undoc.Integer)
}

// The models are what the decoders of [Rate], [ManagedClient] and [Transaction]
// read.
type (
	rateFields Rate
	rateModel  struct {
		rateFields

		CurrencyCodeA ccy.CodeOrText `json:"currencyCodeA"`
		CurrencyCodeB ccy.CodeOrText `json:"currencyCodeB"`
	}

	managedClientFields ManagedClient
	managedClientModel  struct {
		managedClientFields

		TIN codeText `json:"tin"`
	}

	transactionFields Transaction
	transactionModel  struct {
		transactionFields

		MCC         numericCode      `json:"mcc"`
		OriginalMCC numericCode      `json:"originalMcc"`
		Currency    ccy.CodeOrDigits `json:"currencyCode"`
		EDRPOU      codeText         `json:"counterEdrpou"`
	}
)

// ReadsAs says which type a report gives.
func (*numericCode) ReadsAs() reflect.Type { return reflect.TypeFor[int32]() }

// codeText is a field that [textOrNumber] reads.
type codeText string

func (c *codeText) UnmarshalJSON(data []byte) error {
	s, err := textOrNumber(json.RawMessage(data))
	*c = codeText(s)

	return err
}

// ReadsAs says which type a report gives.
func (*codeText) ReadsAs() reflect.Type { return reflect.TypeFor[string]() }

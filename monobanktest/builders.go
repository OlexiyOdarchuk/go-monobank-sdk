package monobanktest

import (
	"net/http"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/bank"
)

// Builders are preset scenarios so you do not have to write .Handle
// by hand. Each one returns the *Server for chaining.

// WithClientInfo binds the response of GET /personal/client-info to
// the given ClientInfo. It stubs BOTH the Personal API and the
// Corporate API (they share the same path). Give info an ID: without
// a clientId personal.Client.ClientInfo returns an error.
func (s *Server) WithClientInfo(info *bank.ClientInfo) *Server {
	s.Handle(http.MethodGet, "/personal/client-info", JSON(info))
	return s
}

// WithClientInfoWithoutBalances is [Server.WithClientInfo] for accounts
// that come without balance and creditLimit, as the corporate API lists
// them with the permissions "S" or "F" alone. Both fields are left out
// of every account, those of managed clients included, whatever their
// values in info, so the decoded accounts have [bank.Account.HasBalance]
// and [bank.Account.HasCreditLimit] false. Jars keep their balance.
func (s *Server) WithClientInfoWithoutBalances(info *bank.ClientInfo) *Server {
	s.Handle(http.MethodGet, "/personal/client-info", ResponderFunc(func(w http.ResponseWriter, r *http.Request) {
		// Built per request: like WithClientInfo, it serves info as it
		// is at the time of the call.
		JSON(withoutBalances(info)).RespondHTTP(w, r)
	}))
	return s
}

// The *WithoutBalances types encode like the bank types they embed,
// except for the fields declared here: these hide the embedded fields
// with the same JSON names.
type accountWithoutBalances struct {
	bank.Account
	Balance     *struct{} `json:"balance,omitempty"`
	CreditLimit *struct{} `json:"creditLimit,omitempty"`
}

type managedClientWithoutBalances struct {
	bank.ManagedClient
	Accounts []accountWithoutBalances `json:"accounts"`
}

type clientInfoWithoutBalances struct {
	bank.ClientInfo
	Accounts       []accountWithoutBalances       `json:"accounts"`
	ManagedClients []managedClientWithoutBalances `json:"managedClients,omitempty"`
}

func withoutBalances(info *bank.ClientInfo) any {
	if info == nil {
		return info
	}
	out := clientInfoWithoutBalances{ClientInfo: *info, Accounts: accountsWithoutBalances(info.Accounts)}
	for _, m := range info.ManagedClients {
		out.ManagedClients = append(out.ManagedClients, managedClientWithoutBalances{
			ManagedClient: m,
			Accounts:      accountsWithoutBalances(m.Accounts),
		})
	}
	return out
}

func accountsWithoutBalances(accounts bank.Accounts) []accountWithoutBalances {
	if accounts == nil {
		return nil
	}
	out := make([]accountWithoutBalances, len(accounts))
	for i, a := range accounts {
		out[i] = accountWithoutBalances{Account: a}
	}
	return out
}

// WithRates binds the response of GET /bank/currency to the given
// list of rates; nil is an empty list, because the bank sends no null. Use with
// bank.Client.Rates or as a source for [bank.Rates.Convert] in tests.
func (s *Server) WithRates(rates bank.Rates) *Server {
	if rates == nil {
		rates = bank.Rates{}
	}
	s.Handle(http.MethodGet, "/bank/currency", JSON(rates))
	return s
}

// WithServerKey binds the response of GET /bank/sync to a raw
// payload (on the wire: the fields serverKeyId, serverPubKey,
// serverTimeMsec). The [bank.ServerKey] constructor is private, so
// the builder takes a raw map you control the format of. For a key that
// signs webhooks use [Server.WithPersonalWebhookKey].
//
//	srv.WithServerKey(map[string]any{
//	    "serverKeyId": "k1",
//	    "serverPubKey": "BNDZP+AGo...",  // base64 uncompressed point
//	    "serverTimeMsec": 1700000000000,
//	})
func (s *Server) WithServerKey(payload any) *Server {
	s.Handle(http.MethodGet, "/bank/sync", JSON(payload))
	return s
}

// WithStatement binds every GET /personal/statement/{account}/*
// call to the same list of transactions; nil is an empty list. Other accounts return 404 —
// the test explicitly does not expect those calls.
//
// Works identically for the Personal and Corporate Open API (the
// path is the same).
//
// The rows go over the wire as JSON, which carries only Currency, so
// the client decodes them by the rule in [bank.Transaction]: the Code
// set on a fixture's Amount, Balance, CashbackAmount or CommissionRate
// is not kept. Those fields come back tagged with Currency only when
// Amount equals OperationAmount and is not zero, and with a zero Code
// otherwise; OperationAmount always gets Currency.
func (s *Server) WithStatement(account string, txs bank.Transactions) *Server {
	if txs == nil {
		txs = bank.Transactions{}
	}
	s.HandlePrefix(http.MethodGet, "/personal/statement/"+account+"/", JSON(txs))
	return s
}

// WithWebHookSubscription binds POST /personal/webhook (Personal API)
// to 200 OK — enough for tests that only check that the call was
// made. To verify the request body, use [Server.Handle] directly.
func (s *Server) WithWebHookSubscription() *Server {
	s.Handle(http.MethodPost, "/personal/webhook", Status(http.StatusOK))
	return s
}

// WithPaymentCreate binds POST /personal/payment/create to a [Responder].
// Use [JSON] for a successful response or [Error] for a bank refusal.
func (s *Server) WithPaymentCreate(r Responder) *Server {
	s.Handle(http.MethodPost, "/personal/payment/create", r)
	return s
}

// WithPaymentStatus binds POST /personal/payment/status to a [Responder].
// Use [JSON] for a successful response or [Error] for a bank refusal.
func (s *Server) WithPaymentStatus(r Responder) *Server {
	s.Handle(http.MethodPost, "/personal/payment/status", r)
	return s
}

// WithPaymentCancel binds POST /personal/payment/cancel to a [Responder].
// Use [JSON] for a successful response or [Error] for a bank refusal.
func (s *Server) WithPaymentCancel(r Responder) *Server {
	s.Handle(http.MethodPost, "/personal/payment/cancel", r)
	return s
}

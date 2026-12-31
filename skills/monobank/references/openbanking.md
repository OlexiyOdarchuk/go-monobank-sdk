# Open Banking

Build the client with `openbanking.NewMTLS`. A test certificate comes from a client of
`openbanking.NewSandbox`: `openbanking.Client.RequestTestCertificate`, then
`openbanking.Client.TestCertificateStatus`. It works against `openbanking.BaseURLStage`.

After `openbanking.Client.StartConsentAuthorisation` poll
`openbanking.Client.ConsentStatus` until `openbanking.ConsentStatus.IsValid` or
`openbanking.ConsentStatus.IsFinal`, with a time limit. A redirect back to the
application does not prove that the consent is valid.

Read a statement with `openbanking.Client.TransactionsAll`. Check the error on each
iteration: it can follow valid rows, and what was read is then incomplete. Rows do not say
whether they are booked or pending, so ask for the two apart if it matters. An amount is text;
`openbanking.Amount.Money` converts it exactly or reports that it cannot.

The calls that create a consent, a payment or an authorisation are sent once. After an
`openbanking.AcceptedError` the bank accepted the request, so do not repeat it: the result
returned with the error has what could be read. The text of an API error is the bank's first
message; `openbanking.Messages` gives all of them.

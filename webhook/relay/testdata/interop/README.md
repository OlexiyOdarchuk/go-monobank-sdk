# Files for tests of two SDKs

go-monobank-sdk and monobank-rs both implement the webhook relay (protocol `relay/1`).
These files were written by a relay, so that the tests of either SDK can check that it
reads what the other one writes. Each SDK has a directory, `go/` and `rust/`.

Everything in them is made up: the ids, the names, the events, the `example.com`
addresses. The keys were made for these files only. No private key and no relay key is
stored, only the public key and the SHA-256 digests that the formats hold.

| File | What it is | Written by |
|---|---|---|
| `go/state.json` | The relay's state file | go-monobank-sdk, commit `5d237466` |
| `go/deliveries.json` | Requests as a target got them, and the answer to a pull | go-monobank-sdk, commit `5d237466` |
| `rust/state.json`, `rust/deliveries.json` | The same cases; ids, keys, times and some headers differ | monobank-rs, copied from its commit `12ca62ef` |

## `state.json`

Exactly as the relay wrote it. The times are in January 2000.

- Keys: with every field set (a scope with every filter field, 3 targets, used, and an
  `expiresAt` that in `go/` is later than the maximum is now, 253402207200, so it is read as
  the maximum; `rust/` and a file written again have 253402207200 there); with nothing set;
  one that pulled events; one that expired in 2000, which a relay drops at start together
  with its target.
- Targets: of keys, of the account token and the admin with a slot and without one, adopted;
  two paused, one with a last success, one that is failing; one target for each filter field.
  A target set in code (`static`) was there too, and is never in the file.

`targets` is left out when there are none, `slot` when it is false, and in a filter each
field that is not set. Every other field is always written, `null` where a time is not set.

To load all of it without a target being held back, use an admin secret, an account check and
an ingress address other than the targets', such as `https://relay.example.com/mono/hook`.

## `deliveries.json`

Bodies are base64 of the exact bytes. `publicKey` is in the form of `serverPubKey` of the
bank's `/bank/sync` (base64 of the uncompressed secp256k1 point), and `X-Sign` is the ECDSA
signature of the body's SHA-256, `r` and `s` in 32 bytes each.

- `deliveries`: `one relay` has `X-Mono-Relay-Hops: 1`; `two relays` passed two of them, one
  behind the other, and has `2`; the third has a fractional amount, so neither SDK reads it as
  an event (`parses` is false), but it is signed and relayed all the same.
- `pulled`: the answer of `GET /relay/v1/events/next` with the event of `one relay`.

The events are old by now: turn the receiver's check of an event's age off.

## Writing them again

A file here stands for what a released or merged version writes, so do not write over it when
the format changes: add a new file next to it. To write both into a directory:

```sh
RELAY_INTEROP_OUT=/some/directory GOWORK=off go test -run TestWriteInterop ./webhook/relay
```

`webhook/relay/interop_write_test.go` has the code. The ids and keys differ in every run.

package relay

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
)

// WebhookClient reads and sets the account's webhook at the bank, for
// [Relay.AdoptExisting]. *personal.Client implements it; it must use the
// owner's token and talk to the bank itself, not to a relay.
type WebhookClient interface {
	ClientInfoReader
	SetWebHook(ctx context.Context, uri string) error
}

// bankWebhook reads the webhook the bank has, and whether it is
// APIOptions.IngressURL.
func (r *Relay) bankWebhook(ctx context.Context, c ClientInfoReader) (raw string, here bool, err error) {
	if r.api == nil {
		return "", false, ErrNoAPI
	}
	if c == nil {
		return "", false, errors.New("relay: no client to read the bank's webhook with")
	}
	info, err := c.ClientInfo(ctx)
	if err != nil {
		return "", false, fmt.Errorf("relay: read the bank's webhook: %w", err)
	}
	if info == nil {
		return "", false, errors.New("relay: read the bank's webhook: the client returned no client-info")
	}
	u, err := url.Parse(r.api.ingress)
	if err != nil {
		return "", false, errors.New("relay: IngressURL cannot be parsed")
	}

	return info.WebHookURL, info.WebHookURL != "" && sameURL(u, info.WebHookURL), nil
}

// BankWebhookPointsHere reports whether the bank sends events to
// [APIOptions.IngressURL], for an occasional check: a program that sets
// its own webhook at the bank again takes it from the relay, which then
// gets no events. The bank allows one read of client-info per 60 s.
func (r *Relay) BankWebhookPointsHere(ctx context.Context, c ClientInfoReader) (bool, error) {
	_, here, err := r.bankWebhook(ctx, c)

	return here, err
}

// AdoptExisting puts the relay in front of the program that has the
// account's webhook now. It reads the webhook from the bank, sends it a
// GET, which must be answered with 200, adds it as a target with an empty
// filter, and sets the bank's webhook to [APIOptions.IngressURL], which
// must be served already: the bank sends it a GET too. It does nothing
// when the bank's webhook is the relay's already.
//
// The old webhook must pass the address rules of targets registered over
// HTTP; AllowPrivateTargets does not apply to it. As any target, it gets
// only the events of accounts the relay passes on.
//
// When the bank refuses the new webhook, the target is removed again, or
// put back as it was if the relay had it, also when ctx has ended; an
// error in that is joined to the one returned. If the process stops
// before the bank's webhook is set, the target stays and the bank still
// sends events to the old webhook: call AdoptExisting again. Calls run
// one after another.
//
// No error holds the webhook's URL.
func (r *Relay) AdoptExisting(ctx context.Context, c WebhookClient) error {
	if r.api == nil {
		return ErrNoAPI
	}
	if c == nil {
		return errors.New("relay: no client to set the bank's webhook with")
	}
	a := r.api
	// The bank has one webhook: another call reads it once this one has
	// set it, or undone its target.
	select {
	case a.adopting <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-a.adopting }()
	old, here, err := r.bankWebhook(ctx, c)
	if err != nil || here {
		return err
	}
	var added registration
	var before *registration
	if old != "" {
		added, before, err = a.addTarget(ctx, ownerAdopted, old, false, nil)
		if err != nil {
			return fmt.Errorf("relay: add the bank's webhook as a target: %w", err)
		}
	}
	err = c.SetWebHook(ctx, a.ingress)
	if err == nil {
		return nil
	}
	err = fmt.Errorf("relay: set the bank's webhook: %w", err)
	if old == "" {
		return err
	}

	return errors.Join(err, a.changeTargets(context.WithoutCancel(ctx), func(gs []registration) ([]registration, error) {
		i := slices.IndexFunc(gs, func(g registration) bool {
			// Not one that somebody has changed since.
			return g.target == added.target && g.revision == added.revision
		})
		if i < 0 {
			return gs, nil
		}
		if before == nil {
			return slices.Delete(gs, i, i+1), nil
		}
		gs[i] = *before

		return gs, nil
	}))
}

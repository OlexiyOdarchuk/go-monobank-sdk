package relay

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
)

// WebhookClient is the part of personal.Client used by [Relay.AdoptExisting].
// It must point to the bank and use the owner's token.
type WebhookClient interface {
	ClientInfoReader
	SetWebHook(context.Context, string) error
}

func (r *Relay) bankHook(ctx context.Context, c ClientInfoReader) (string, bool, error) {
	if r.api == nil {
		return "", false, ErrNoAPI
	}
	if c == nil {
		return "", false, errors.New("relay: missing bank client")
	}
	info, err := c.ClientInfo(ctx)
	if err != nil {
		return "", false, fmt.Errorf("relay: read bank webhook: %w", err)
	}
	if info == nil {
		return "", false, errors.New("relay: missing bank profile")
	}
	u, _ := url.Parse(r.api.ingress)
	return info.WebHookURL, sameURL(u, info.WebHookURL), nil
}

// BankWebhookPointsHere checks whether the bank still sends events to
// [APIOptions.IngressURL]. An old application can take the webhook back.
func (r *Relay) BankWebhookPointsHere(ctx context.Context, c ClientInfoReader) (bool, error) {
	_, here, err := r.bankHook(ctx, c)
	return here, err
}

// AdoptExisting validates the bank's current webhook and registers it
// with an empty filter before switching the bank to [APIOptions.IngressURL].
// Start serving the ingress first. If the switch fails, the relay removes
// the new target or restores the previous settings of a re-adopted URL.
// The returned error includes any rollback failure.
func (r *Relay) AdoptExisting(ctx context.Context, c WebhookClient) error {
	if r.api == nil {
		return ErrNoAPI
	}
	// The bank has only one slot. Finish any rollback before another
	// takeover reads that slot. Ordinary API operations remain available.
	select {
	case r.api.adopting <- struct{}{}:
		defer func() { <-r.api.adopting }()
	case <-ctx.Done():
		return ctx.Err()
	}
	old, here, err := r.bankHook(ctx, c)
	if err != nil || here {
		return err
	}
	var g registration
	var previous *registration
	if old != "" {
		g, previous, err = r.api.addTarget(ctx, "adopted", old, false, nil)
		if err != nil {
			return fmt.Errorf("relay: adopt webhook: %w", err)
		}
	}
	if err = c.SetWebHook(ctx, r.api.ingress); err != nil {
		err = fmt.Errorf("relay: set bank webhook: %w", err)
		if old != "" {
			rollback := r.api.changeTargets(func(gs *[]registration) *apiError {
				for i, current := range *gs {
					if current.id != g.id || current.revision != g.revision {
						continue
					}
					if previous == nil {
						*gs = slices.Delete(*gs, i, i+1)
					} else {
						(*gs)[i] = *previous
					}
					break
				}
				return nil
			})
			return errors.Join(err, rollback)
		}
		return err
	}
	return nil
}

package relay

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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
// only the target it just added and reports any rollback error as well.
func (r *Relay) AdoptExisting(ctx context.Context, c WebhookClient) error {
	old, here, err := r.bankHook(ctx, c)
	if err != nil || here {
		return err
	}
	var g registration
	var added bool
	if old != "" {
		g, added, err = r.api.addTarget(ctx, "adopted", old, false, nil)
		if err != nil {
			return fmt.Errorf("relay: adopt webhook: %w", err)
		}
	}
	if err = c.SetWebHook(ctx, r.api.ingress); err != nil {
		err = fmt.Errorf("relay: set bank webhook: %w", err)
		if added {
			_, rollback := r.api.editTarget(credential{kind: credAdmin}, g.id, nil, nil, true)
			return errors.Join(err, rollback)
		}
		return err
	}
	return nil
}

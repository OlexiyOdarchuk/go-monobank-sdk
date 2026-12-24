package jar

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/currency"
	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// LogValue implements [slog.LogValuer]. The owner's name and icon point
// at a person, and a jar's title is user-written and often carries a
// name or a medical purpose, so they are reduced to their presence, as
// in the bank package's Jar.
func (i Info) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("jarId", i.JarID),
		slog.String("currency", currency.Code(i.Currency).String()),
		slog.String("amount", i.Money().String()),
		slog.String("goal", i.GoalMoney().String()),
		slog.Bool("titleSet", i.Title != ""),
		slog.Bool("ownerNameSet", i.OwnerName != ""),
		slog.Bool("ownerIconSet", i.OwnerIcon != ""),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [Info.LogValue] gives slog.
func (i Info) Format(f fmt.State, verb rune) { redact.Format(f, verb, i.LogValue()) }

// LogValue implements [slog.LogValuer]. Name, Description and Avatar are
// reduced to their presence, for the reason given on [Info.LogValue].
// The amounts are the minor units the bank sent: this answer has no
// currency.
func (s SendInfo) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("longJarId", s.LongJarID),
		slog.Int64("jarAmount", s.JarAmount),
		slog.Int64("jarGoal", s.JarGoal),
		slog.String("jarStatus", s.JarStatus),
		slog.Bool("isTrusted", s.IsTrusted),
		slog.Bool("nameSet", s.Name != ""),
		slog.Bool("descriptionSet", s.Description != ""),
		slog.Bool("avatarSet", s.Avatar != ""),
	)
}

// Format prints, for every verb that formats the value (not %p or a
// misplaced %w, which fmt handles itself), the masked view that
// [SendInfo.LogValue] gives slog.
func (s SendInfo) Format(f fmt.State, verb rune) { redact.Format(f, verb, s.LogValue()) }

package business

import (
	"fmt"
	"log/slog"

	"github.com/OlexiyOdarchuk/go-monobank-sdk/v2/internal/redact"
)

// The types that read answers hold the same personal data as the exported
// ones and are never handed out, so each prints only as a mask. Without
// these methods an embedded type would lend them its own.

func maskValue() slog.Value { return slog.StringValue(redact.Mask) }

func maskFormat(f fmt.State, verb rune) { redact.Format(f, verb, maskValue()) }

func (accountAnswer) LogValue() slog.Value          { return maskValue() }
func (accountAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (balancePointAnswer) LogValue() slog.Value          { return maskValue() }
func (balancePointAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (statementRow) LogValue() slog.Value          { return maskValue() }
func (statementRow) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (statementKey) LogValue() slog.Value          { return maskValue() }
func (statementKey) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (registryStatusAnswer) LogValue() slog.Value          { return maskValue() }
func (registryStatusAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (contactsAnswer) LogValue() slog.Value          { return maskValue() }
func (contactsAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (recipientsAnswer) LogValue() slog.Value          { return maskValue() }
func (recipientsAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (statementPage) LogValue() slog.Value          { return maskValue() }
func (statementPage) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (uploadAnswer) LogValue() slog.Value          { return maskValue() }
func (uploadAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (importStatusAnswer) LogValue() slog.Value          { return maskValue() }
func (importStatusAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

func (sendAnswer) LogValue() slog.Value          { return maskValue() }
func (sendAnswer) Format(f fmt.State, verb rune) { maskFormat(f, verb) }

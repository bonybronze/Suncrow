package server

import (
	"context"
	"strings"

	"github.com/LCUstiEcho/suncrow/db"
)

const (
	settingLLMPriceCurrency = "llm_price_currency"
	llmPriceCurrencyDefault = "EUR"
)

// llmPriceCurrency returns the accounting currency used to interpret the four
// per-profile price fields. Prices are never converted; changing this setting
// re-labels existing numbers.
func llmPriceCurrency(pg *db.DB) string {
	return llmPriceCurrencyCtx(context.Background(), pg)
}

func llmPriceCurrencyCtx(ctx context.Context, pg *db.DB) string {
	if pg == nil {
		return llmPriceCurrencyDefault
	}
	values, err := pg.GetSettingsCtx(ctx, []string{settingLLMPriceCurrency})
	raw, ok := values[settingLLMPriceCurrency]
	if err != nil || !ok {
		return llmPriceCurrencyDefault
	}
	switch currency := strings.ToUpper(strings.TrimSpace(raw)); currency {
	case "CNY", "USD", "EUR":
		return currency
	default:
		return llmPriceCurrencyDefault
	}
}

func validLLMPriceCurrency(currency string) bool {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "CNY", "USD", "EUR":
		return true
	default:
		return false
	}
}

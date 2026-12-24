package provider

import (
	"context"
	"encoding/json"
	"net/http"
)

// deepSeek has one source: the balance in each currency.
type deepSeek struct{ adapter }

func (deepSeek) ID() string { return "deepseek" }

func (d deepSeek) Collect(ctx context.Context) []Read {
	return tried([]Read{d.account(ctx, source{
		name:   SourceBalance,
		method: http.MethodGet,
		url:    "https://api.deepseek.com/user/balance",
		header: bearer,
		parse:  parseDeepSeekBalance,
	})})
}

// parseDeepSeekBalance accepts balances below zero.
func parseDeepSeekBalance(body []byte, r *Read) bool {
	var answer struct {
		Infos []struct {
			Currency string `json:"currency"`
			Total    string `json:"total_balance"`
			Granted  string `json:"granted_balance"`
			ToppedUp string `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	if json.Unmarshal(body, &answer) != nil || len(answer.Infos) == 0 || len(answer.Infos) > maxItems {
		return false
	}
	seen := map[string]bool{}
	for _, info := range answer.Infos {
		if !currencyCode.MatchString(info.Currency) || seen[info.Currency] {
			return false
		}
		seen[info.Currency] = true

		total, ok1 := amount(info.Total)
		granted, ok2 := amount(info.Granted)
		toppedUp, ok3 := amount(info.ToppedUp)
		if !ok1 || !ok2 || !ok3 {
			return false
		}
		r.Balances = append(r.Balances, Balance{
			Currency: info.Currency, Total: total, Granted: &granted, ToppedUp: &toppedUp,
		})
	}
	return true
}

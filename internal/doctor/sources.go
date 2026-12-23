package doctor

import (
	"net/http"
	"net/url"
	"time"
)

// provider is a service whose sources share one API key.
type provider struct {
	name    string
	keyEnv  string
	sources []source
}

// source is one documented endpoint to try.
type source struct {
	name   string
	method string
	url    string
	query  url.Values
	auth   func(h http.Header, key string)

	// fields lists the documented response fields. A "?" suffix marks the
	// ones that may be absent.
	fields []string
	// enums lists the documented values of some string fields.
	enums map[string][]string
}

func bearer(h http.Header, key string) { h.Set("Authorization", "Bearer "+key) }

func xAPIKey(h http.Header, key string) { h.Set("x-api-key", key) }

// under prefixes every field name with a parent path.
func under(parent string, names ...string) []string {
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = parent + "." + name
	}
	return paths
}

func concat(groups ...[]string) []string {
	var all []string
	for _, g := range groups {
		all = append(all, g...)
	}
	return all
}

func providers(now time.Time) []provider {
	return []provider{nanoGPT(now), deepSeek(), mistral()}
}

func nanoGPT(now time.Time) provider {
	today := now.UTC()
	counters := []string{
		"requests", "costUsd", "refundedUsd", "netCostUsd",
		"inputTokens", "outputTokens", "reasoningTokens", "totalTokens",
	}
	quota := []string{"used", "remaining", "percentUsed", "resetAt", "degraded?"}

	return provider{
		name:   "NanoGPT",
		keyEnv: "NANOGPT_API_KEY",
		sources: []source{
			{
				name:   "balance",
				method: http.MethodPost,
				url:    "https://api.nano-gpt.com/api/check-balance",
				auth:   xAPIKey,
				fields: []string{"usd_balance", "nano_balance", "nanoDepositAddress"},
			},
			{
				name:   "spend, last 7 days",
				method: http.MethodGet,
				url:    "https://api.nano-gpt.com/api/v1/usage",
				query: url.Values{
					"from":     {today.AddDate(0, 0, -6).Format(time.DateOnly)},
					"to":       {today.Format(time.DateOnly)},
					"group_by": {"day,model"},
				},
				auth: bearer,
				fields: concat(
					[]string{
						"object", "scope", "apiKey", "apiKey.id", "from", "to",
						"timezone", "groupBy", "asOf", "source", "totals",
						"byDay", "byModel", "byDayModel",
					},
					under("source", "rollupDays", "liveDays", "missingRollupDays"),
					under("totals", counters...),
					under("byDay[]", "date"), under("byDay[]", counters...),
					under("byModel[]", "model"), under("byModel[]", counters...),
					under("byDayModel[]", "date", "model"), under("byDayModel[]", counters...),
				),
			},
			{
				name:   "subscription",
				method: http.MethodGet,
				url:    "https://api.nano-gpt.com/api/subscription/v1/usage",
				auth:   bearer,
				fields: concat(
					[]string{
						"active", "state", "allowOverage?", "limits", "period",
						"dailyInputTokens", "weeklyInputTokens", "dailyImages",
						"tokens?", "usageUnits?", "tokenLimits?", "routing?",
						"period.currentPeriodEnd", "tokenLimits.total",
					},
					under("limits", "dailyInputTokens", "weeklyInputTokens", "dailyImages"),
					under("dailyInputTokens", quota...),
					under("weeklyInputTokens", quota...),
					under("dailyImages", quota...),
					under("tokens", quota...),
					under("routing", "recommendedMode", "reason",
						"subscriptionQuotaAvailable", "paidSpendPolicyAllowsBalance"),
				),
				enums: map[string][]string{
					"state":                   {"active", "grace", "inactive"},
					"routing.recommendedMode": {"subscription", "paygo", "unavailable"},
				},
			},
		},
	}
}

func deepSeek() provider {
	return provider{
		name:   "DeepSeek",
		keyEnv: "DEEPSEEK_API_KEY",
		sources: []source{{
			name:   "balance",
			method: http.MethodGet,
			url:    "https://api.deepseek.com/user/balance",
			auth:   bearer,
			fields: concat(
				[]string{"is_available", "balance_infos"},
				under("balance_infos[]", "currency", "total_balance", "granted_balance", "topped_up_balance"),
			),
			enums: map[string][]string{"balance_infos[].currency": {"USD", "CNY"}},
		}},
	}
}

func mistral() provider {
	budget := []string{
		"currency?", "initial_budget", "payg_enabled?", "reset_at", "usage_percentage", "windows?",
		"windows[].amount", "windows[].counts_for", "windows[].name",
		"windows[].resets_at", "windows[].usage_percentage", "windows[].used",
	}
	windowNames := []string{"month", "seat_month", "week", "5h"}

	return provider{
		name:   "Mistral",
		keyEnv: "MISTRAL_API_KEY",
		sources: []source{
			{
				name:   "subscription",
				method: http.MethodGet,
				url:    "https://api.mistral.ai/v1/billing/subscription",
				auth:   bearer,
				fields: []string{"enterprise", "payg_enabled", "plan_name", "vibe_payg_enabled"},
				enums:  map[string][]string{"plan_name": {"FREE", "INDIVIDUAL", "EDU", "TEAM"}},
			},
			{
				// The documentation also lists a DashboardContextAuth header
				// without explaining it: try the Bearer key alone first.
				name:   "budget",
				method: http.MethodGet,
				url:    "https://api.mistral.ai/v1/billing/budget",
				auth:   bearer,
				fields: concat(
					[]string{"api_budget", "vibe_budget"},
					under("api_budget", budget...),
					under("vibe_budget", budget...),
				),
				enums: map[string][]string{
					"api_budget.windows[].name":  windowNames,
					"vibe_budget.windows[].name": windowNames,
				},
			},
		},
	}
}

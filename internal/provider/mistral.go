package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

const mistralAPI = "https://api.mistral.ai/v1/billing"

// mistral reads the plan and the allowance of Vibe.
type mistral struct{ adapter }

func (mistral) ID() string { return "mistral" }

func (m mistral) Collect(ctx context.Context) []Read {
	sources := []source{
		{name: SourceSubscription, url: mistralAPI + "/subscription", parse: m.parsePlan},
		{name: SourceQuota, url: mistralAPI + "/budget", parse: m.parseBudget},
	}
	reads := make([]Read, len(sources))
	tasks := make([]func(), len(sources))
	for i, src := range sources {
		src.method, src.header = http.MethodGet, bearer
		tasks[i] = func() { reads[i] = m.account(ctx, src) }
	}
	atOnce(tasks...)
	return tried(reads)
}

func (m mistral) parsePlan(body []byte, r *Read) bool {
	var answer struct {
		Plan string `json:"plan_name"`
	}
	if json.Unmarshal(body, &answer) != nil {
		return false
	}
	plan, ok := m.text(answer.Plan)
	if !ok {
		return false
	}
	state := SubActive
	if plan == "FREE" {
		state = SubInactive
	}
	r.Subscription = &Subscription{State: state, Plan: plan}
	return true
}

// parseBudget reads vibe_budget only. The other budget is for the API, and the
// fields at the top level are not documented.
func (m mistral) parseBudget(body []byte, r *Read) bool {
	var answer struct {
		Merged bool `json:"merged"`
		Vibe   *struct {
			Included      *bool       `json:"included"`
			InitialBudget json.Number `json:"initial_budget"`
			Used          json.Number `json:"usage_percentage"`
			ResetAt       *string     `json:"reset_at"`
			Windows       []struct {
				Name     string      `json:"name"`
				Used     json.Number `json:"usage_percentage"`
				ResetsAt *string     `json:"resets_at"`
			} `json:"windows"`
		} `json:"vibe_budget"`
	}
	// Merged budgets would have a meaning that is not known.
	if json.Unmarshal(body, &answer) != nil || answer.Merged || answer.Vibe == nil {
		return false
	}
	vibe := answer.Vibe

	// Without an allowance there are no quotas: it is not an allowance at 0%.
	if vibe.Included != nil {
		if !*vibe.Included {
			return true
		}
	} else if initial, err := strconv.ParseFloat(string(vibe.InitialBudget), 64); err != nil || initial <= 0 {
		return true
	}

	seen := map[string]bool{}
	add := func(window string, usedPercent json.Number, resetsAt *string) bool {
		used, ok := percent(usedPercent, 1)
		if !ok || seen[window] {
			return false
		}
		seen[window] = true
		quota := Quota{Window: window, UsedPercent: used}
		// Without a time, the window starts with the next request.
		if resetsAt != nil {
			t, err := time.Parse(time.RFC3339, *resetsAt)
			if err != nil {
				return false
			}
			quota.ResetsAt = t.UTC()
		}
		r.Quotas = append(r.Quotas, quota)
		return true
	}

	if len(vibe.Windows) == 0 {
		return add("month", vibe.Used, vibe.ResetAt)
	}
	if len(vibe.Windows) > maxItems {
		return false
	}
	for _, w := range vibe.Windows {
		name, ok := m.text(w.Name)
		if !ok || !add(name, w.Used, w.ResetsAt) {
			return false
		}
	}
	return true
}

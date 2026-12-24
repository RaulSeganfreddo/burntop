// Package claude gets the subscription limits of Claude Code from its status
// line or from its /usage command, and configures the status line to send them.
//
// Of the document that Claude Code sends to the status line, only the
// identifier of the session, the time spent waiting for the API and the limits
// are read: the rest holds paths and names that must not be kept or shown.
package claude

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
)

// The identifier of Claude Code in the configuration and in the store.
const providerID = "claude"

const (
	// A usage can exceed 100, but not by this much.
	maxPercent = 100_000
	// The year 2100, in Unix seconds: a later reset is not a time in seconds.
	maxReset = 4_102_444_800
)

// limits is what is kept of one document.
type limits struct {
	session string
	apiTime string // grows with each answer the session gets
	reads   []provider.Read
}

// parse reads the document of the status line. Its errors never quote it.
func parse(data []byte, now time.Time) (limits, error) {
	var doc struct {
		SessionID string `json:"session_id"`
		Cost      struct {
			TotalAPIDuration json.Number `json:"total_api_duration_ms"`
		} `json:"cost"`
		RateLimits struct {
			FiveHour json.RawMessage `json:"five_hour"`
			SevenDay json.RawMessage `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return limits{}, errors.New("the input of the status line is not the expected JSON")
	}

	l := limits{session: doc.SessionID, apiTime: string(doc.Cost.TotalAPIDuration)}
	for _, w := range []struct {
		source, window string
		data           json.RawMessage
	}{
		{provider.SourceLimit5h, "5h", doc.RateLimits.FiveHour},
		{provider.SourceLimit7d, "7d", doc.RateLimits.SevenDay},
	} {
		quota, ok := parseWindow(w.data, now)
		if !ok {
			continue
		}
		quota.Window = w.window
		l.reads = append(l.reads, provider.Read{
			Source:       w.source,
			At:           now,
			Subscription: &provider.Subscription{State: provider.SubActive},
			Quotas:       []provider.Quota{quota},
		})
	}
	return l, nil
}

// parseWindow reads one window. It returns false for one that is missing, that
// is already over or that makes no sense, which leaves what was known about it.
func parseWindow(data json.RawMessage, now time.Time) (provider.Quota, bool) {
	var w struct {
		Used     *float64 `json:"used_percentage"`
		ResetsAt *float64 `json:"resets_at"` // Unix seconds
	}
	if json.Unmarshal(data, &w) != nil || w.Used == nil || w.ResetsAt == nil {
		return provider.Quota{}, false
	}
	if *w.Used < 0 || *w.Used > maxPercent || *w.ResetsAt < 1 || *w.ResetsAt > maxReset {
		return provider.Quota{}, false
	}
	resetsAt := time.Unix(int64(*w.ResetsAt), 0).UTC()
	return provider.Quota{UsedPercent: w.Used, ResetsAt: resetsAt}, resetsAt.After(now)
}

// Package provider reads balances, quotas and spend from each service. There
// is one adapter per provider; the rest of the program knows only the types in
// this file.
package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
)

// Provider reads every source of one service.
type Provider interface {
	ID() string
	// Collect tries every source once, apart from those to skip. A source that
	// fails does not hide the others: each has its own Read.
	Collect(ctx context.Context) []Read
}

// The sources a Read can come from.
const (
	SourceBalance      = "balance"
	SourceSubscription = "subscription"
	SourceQuota        = "quota"
	SourceSpend        = "spend"
	// One for each window of Claude Code, so that a window that is missing
	// keeps its last value.
	SourceLimit5h = "5h limit"
	SourceLimit7d = "7d limit"
	// Asking Claude Code for both: the attempt, apart from what it finds.
	SourceUsage = "usage command"
)

// Problems of SourceUsage that mean something to the rest of the program.
const (
	// It should cost nothing and did not, so it is not asked for a while.
	ProblemCost = "/usage went to the model and had a cost"
	// The attempt until it has an outcome, which it never gets if we are
	// stopped.
	ProblemUnfinished = "did not finish"
	// ProblemCostUnknown reports that running Claude Code may have had a cost.
	ProblemCostUnknown = "unexpected answer, which does not tell its cost"
)

// SourceRefresh is not something that is read: it says when a run last started to
// try the provider.
const SourceRefresh = "refresh"

// Final tells whether an outcome counts also if the run was stopped: the others
// can come from the stop.
func Final(problem string) bool {
	return problem == "" || problem == ProblemCost || problem == ProblemCostUnknown || Refused(problem)
}

// Refused tells whether a problem means that asking again soon is no use, or
// unwelcome.
func Refused(problem string) bool {
	return Denied(problem) || problem == tooManyRequests
}

// Denied tells whether a problem is about one source with one key, and says
// nothing about the others.
func Denied(problem string) bool { return problem == accessDenied }

// Describe names a source for the user, with the label of its key if any.
func Describe(source, label string) string {
	if label == "" {
		return source
	}
	return fmt.Sprintf("%s, key %q", source, label)
}

// Read is the outcome of trying one source. If Problem is not empty, nothing
// was read and the data fields are empty.
type Read struct {
	Source string
	Label  string // which key, for the sources that are read once per key
	At     time.Time

	// Problem is a short fixed text, safe to show and to store: it never
	// contains a key or anything taken from a response.
	Problem string

	Subscription *Subscription
	Quotas       []Quota
	Balances     []Balance
	Spend        *Spend
}

// SubState tells whether there is a subscription.
type SubState string

// Unknown is not the same as inactive: it must never be shown as "no
// subscription".
const (
	SubActive   SubState = "active"
	SubInactive SubState = "inactive"
	SubUnknown  SubState = "unknown"
)

// Subscription is the state of a subscription and the name of its plan, which
// can be empty.
type Subscription struct {
	State SubState
	Plan  string
}

// Quota is how much of one window of a subscription is used.
type Quota struct {
	Window      string   // such as "5h", "week" or "month"
	UsedPercent *float64 // can exceed 100; nil is unknown, never zero
	ResetsAt    time.Time
}

// Balance is the credit left in one currency. Granted and ToppedUp are the
// parts of Total, if the provider tells them apart.
type Balance struct {
	Currency string // such as "USD"
	Total    money.Micros
	Granted  *money.Micros
	ToppedUp *money.Micros
}

// Spend is what one key spent in a range of UTC days. It replaces whatever was
// known about that key in that range: a day without rows had no spend.
type Spend struct {
	Key      string // the provider's identifier of the key, never the key
	From, To string // such as "2026-01-31", both included
	Rows     []SpendRow
}

// SpendRow is the spend of one day with one model. The cost is before refunds:
// a refund can belong to another day or model, so it is subtracted only from
// totals.
type SpendRow struct {
	Day      string // such as "2026-01-31"
	Model    string
	Currency string
	Cost     money.Micros
	Refunded money.Micros
	Requests int64
	Tokens   Tokens
}

// Tokens are counts of tokens. Nil is unknown, never zero.
type Tokens struct {
	Input, Output, Reasoning, CacheRead, CacheWrite *int64
}

package status

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// The words and sentences that every view of the state shares.
const (
	Unknown = "unknown"

	Empty        = "Nothing to show: no provider is turned on, or no data was collected yet."
	EstimateNote = "Days start at midnight UTC. ~ is an estimate from the changes of the balance."
	PartialNote  = "+ means that some of the spend is missing: it was not read today."
)

// Write prints the state for a person to read, with times in the zone of now.
func Write(w io.Writer, providers []Provider, now time.Time) error {
	var out bytes.Buffer
	if len(providers) == 0 {
		fmt.Fprintln(&out, Empty)
	}
	spend, partial := false, false
	for i, p := range providers {
		if i > 0 {
			fmt.Fprintln(&out)
		}
		fmt.Fprintln(&out, strings.TrimSpace(p.Name+"  "+Kind(p)))
		if len(p.Reads) == 0 {
			fmt.Fprintf(&out, "  no data yet: %s\n", p.Hint)
			continue
		}

		table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
		for _, q := range p.Quotas {
			fmt.Fprintf(table, "  %s\t%s\t%s\t%s\n", q.Window, Percent(q.UsedPercent), Reset(q.ResetsAt, now), Age(q.ObservedAt, now))
		}
		for _, b := range p.Balances {
			fmt.Fprintf(table, "  balance\t%s\t%s\n", Money(b.Total, b.Currency), Age(b.ObservedAt, now))
		}
		table.Flush()

		for _, s := range p.Spend {
			spend = true
			table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
			fmt.Fprint(table, "  spend")
			for _, days := range Periods {
				fmt.Fprint(table, "\t"+PeriodName(days))
			}
			fmt.Fprint(table, "\t\n")
			for _, k := range s.ShownKeys() {
				fmt.Fprintf(table, "    %s%s\t%s\n", k.Name(), amounts(k.Amounts, s, &partial), Age(k.ReadAt, now))
			}
			fmt.Fprintf(table, "    total%s\t%s\n", amounts(s.Total, s, &partial), Age(s.ReadAt, now))
			table.Flush()
			if since := s.CountedSince(now.Location()); since != "" {
				fmt.Fprintf(&out, "    %s\n", since)
			}
		}
		for _, r := range p.Reads {
			if r.Problem != "" {
				fmt.Fprintf(&out, "  %s\n", Problem(r, now))
			}
		}
	}

	if spend {
		fmt.Fprintln(&out, "\n"+EstimateNote)
	}
	if partial {
		fmt.Fprintln(&out, PartialNote)
	}
	// The table pads its last column too.
	for line := range strings.Lines(out.String()) {
		if _, err := fmt.Fprintln(w, strings.TrimRight(line, " \n")); err != nil {
			return err
		}
	}
	return nil
}

// Kind tells how the provider is paid for.
func Kind(p Provider) string {
	payg := len(p.Balances) > 0 || len(p.Spend) > 0
	switch {
	case p.Subscription == nil && !payg:
		return p.Plan
	case p.Subscription == nil:
		return "PAYG"
	case p.Subscription.State == provider.SubUnknown:
		return "subscription unknown"
	case p.Subscription.State == provider.SubInactive && payg:
		return "PAYG"
	case p.Subscription.State == provider.SubActive && payg:
		return "Sub+PAYG"
	case p.Subscription.Plan != "":
		return p.Subscription.Plan
	case p.Plan != "":
		return p.Plan
	}
	return string(p.Subscription.State)
}

// PeriodName names the period of that many days.
func PeriodName(days int) string {
	if days == 1 {
		return "today"
	}
	return fmt.Sprintf("%d days", days)
}

// ShownKeys returns the keys that are worth a line of their own: one key
// without a label is the total.
func (s Spend) ShownKeys() []KeySpend {
	if len(s.Keys) == 1 && s.Keys[0].Label == "" {
		return nil
	}
	return s.Keys
}

// Name is the label of the keys, or what stands for none.
func (k KeySpend) Name() string { return cmp.Or(k.Label, "(no label)") }

// Text is an amount of this spend with its marks, or Unknown.
func (s Spend) Text(a Amount) string {
	if !a.Known {
		return Unknown
	}
	text := Money(a.Value, s.Currency)
	if s.Estimated {
		text = "~" + text
	}
	if a.Partial {
		text += "+"
	}
	return text
}

// CountedSince says from when the spend is known, or nothing if that is from
// before the longest period.
func (s Spend) CountedSince(zone *time.Location) string {
	since := s.Total[len(Periods)-1].Since
	if since.IsZero() {
		return ""
	}
	return "counted since " + since.In(zone).Format("2 Jan 15:04")
}

func amounts(all Amounts, s Spend, partial *bool) string {
	var out strings.Builder
	for _, a := range all {
		*partial = *partial || a.Known && a.Partial
		out.WriteString("\t" + s.Text(a))
	}
	return out.String()
}

// Money shows cents, or more digits for the small amounts that a few requests
// cost.
func Money(m money.Micros, currency string) string {
	sign := ""
	if m < 0 {
		sign, m = "-", -m
	}
	digits, step := 2, money.Unit/100
	if m > 0 && m < money.Unit {
		digits, step = 4, money.Unit/10_000
	}
	if m > 0 && m < step {
		return sign + "<" + symbol(currency, "0.0001")
	}
	m = (m + step/2) / step
	number := fmt.Sprintf("%d.%0*d", m/(money.Unit/step), digits, m%(money.Unit/step))
	return sign + symbol(currency, number)
}

func symbol(currency, number string) string {
	switch currency {
	case "USD":
		return "$" + number
	case "EUR":
		return "€" + number
	}
	return number + " " + currency
}

// Percent is how much of a window is used, or Unknown.
func Percent(used *float64) string {
	if used == nil {
		return Unknown
	}
	return fmt.Sprintf("%.0f%%", *used)
}

// Reset says when a window starts again.
func Reset(at, now time.Time) string {
	switch {
	case at.IsZero():
		return "no reset time"
	case !at.After(now):
		return "reset " + Age(at, now)
	}
	return "resets in " + Span(at.Sub(now))
}

// Age says how long ago a value was read.
func Age(at, now time.Time) string {
	if at.IsZero() {
		return "never read"
	}
	if d := now.Sub(at); d >= time.Minute {
		return Span(d) + " ago"
	}
	return "just now"
}

// Span shows the two largest units of a duration.
func Span(d time.Duration) string {
	minutes := int(d / time.Minute)
	switch hours := minutes / 60; {
	case minutes < 1:
		return "less than 1m"
	case hours < 1:
		return fmt.Sprintf("%dm", minutes)
	case hours < 24:
		return units(hours, "h", minutes%60, "m")
	default:
		return units(hours/24, "d", hours%24, "h")
	}
}

func units(large int, largeUnit string, small int, smallUnit string) string {
	if small == 0 {
		return fmt.Sprintf("%d%s", large, largeUnit)
	}
	return fmt.Sprintf("%d%s %d%s", large, largeUnit, small, smallUnit)
}

// Failure names a source that could not be read, and why.
func Failure(r store.ReadStatus) string {
	return "! " + provider.Describe(r.Source, r.Label) + ": " + r.Problem
}

// Problem is Failure with the age of what was read before it.
func Problem(r store.ReadStatus, now time.Time) string {
	if r.OKAt.IsZero() {
		return Failure(r) + " (never read)"
	}
	return fmt.Sprintf("%s (last read %s)", Failure(r), Age(r.OKAt, now))
}

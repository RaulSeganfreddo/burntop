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

const unknown = "unknown"

// Write prints the state for a person to read, with times in the zone of now.
func Write(w io.Writer, providers []Provider, now time.Time) error {
	var out bytes.Buffer
	if len(providers) == 0 {
		fmt.Fprintln(&out, "Nothing to show: no provider is turned on, or no data was collected yet.")
	}
	spend, partial := false, false
	for i, p := range providers {
		if i > 0 {
			fmt.Fprintln(&out)
		}
		fmt.Fprintln(&out, strings.TrimSpace(p.Name+"  "+kind(p)))
		if len(p.Reads) == 0 {
			fmt.Fprintf(&out, "  no data yet: %s\n", p.Hint)
			continue
		}

		table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
		for _, q := range p.Quotas {
			fmt.Fprintf(table, "  %s\t%s\t%s\t%s\n", q.Window, percent(q.UsedPercent), reset(q.ResetsAt, now), age(q.ObservedAt, now))
		}
		for _, b := range p.Balances {
			fmt.Fprintf(table, "  balance\t%s\t%s\n", amount(b.Total, b.Currency), age(b.ObservedAt, now))
		}
		table.Flush()

		for _, s := range p.Spend {
			spend = true
			table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
			fmt.Fprint(table, "  spend")
			for _, days := range Periods {
				if days == 1 {
					fmt.Fprint(table, "\ttoday")
				} else {
					fmt.Fprintf(table, "\t%d days", days)
				}
			}
			fmt.Fprint(table, "\t\n")
			// One key without a label is the total.
			if len(s.Keys) > 1 || (len(s.Keys) == 1 && s.Keys[0].Label != "") {
				for _, k := range s.Keys {
					fmt.Fprintf(table, "    %s%s\t%s\n", cmp.Or(k.Label, "(no label)"), amounts(k.Amounts, s, &partial), age(k.ReadAt, now))
				}
			}
			fmt.Fprintf(table, "    total%s\t%s\n", amounts(s.Total, s, &partial), age(s.ReadAt, now))
			table.Flush()
			if since := s.Total[len(Periods)-1].Since; !since.IsZero() {
				fmt.Fprintf(&out, "    counted since %s\n", since.In(now.Location()).Format("2 Jan 15:04"))
			}
		}
		for _, r := range p.Reads {
			if r.Problem != "" {
				fmt.Fprintf(&out, "  ! %s: %s\n", provider.Describe(r.Source, r.Label), lastRead(r, now))
			}
		}
	}

	if spend {
		fmt.Fprintln(&out, "\nDays start at midnight UTC. ~ is an estimate from the changes of the balance.")
	}
	if partial {
		fmt.Fprintln(&out, "+ means that some of the spend is missing: it was not read today.")
	}
	// The table pads its last column too.
	for line := range strings.Lines(out.String()) {
		if _, err := fmt.Fprintln(w, strings.TrimRight(line, " \n")); err != nil {
			return err
		}
	}
	return nil
}

// kind tells how the provider is paid for.
func kind(p Provider) string {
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

func amounts(all Amounts, s Spend, partial *bool) string {
	var out strings.Builder
	for _, a := range all {
		text := unknown
		if a.Known {
			text = amount(a.Value, s.Currency)
			if s.Estimated {
				text = "~" + text
			}
			if a.Partial {
				text += "+"
				*partial = true
			}
		}
		out.WriteString("\t" + text)
	}
	return out.String()
}

// amount shows cents, or more digits for the small amounts that a few requests
// cost.
func amount(m money.Micros, currency string) string {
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

func percent(used *float64) string {
	if used == nil {
		return unknown
	}
	return fmt.Sprintf("%.0f%%", *used)
}

func reset(at, now time.Time) string {
	switch {
	case at.IsZero():
		return "no reset time"
	case !at.After(now):
		return "reset " + age(at, now)
	}
	return "resets in " + span(at.Sub(now))
}

func age(at, now time.Time) string {
	if at.IsZero() {
		return "never read"
	}
	if d := now.Sub(at); d >= time.Minute {
		return span(d) + " ago"
	}
	return "just now"
}

// span shows the two largest units of a duration.
func span(d time.Duration) string {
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

func lastRead(r store.ReadStatus, now time.Time) string {
	if r.OKAt.IsZero() {
		return r.Problem + " (never read)"
	}
	return fmt.Sprintf("%s (last read %s)", r.Problem, age(r.OKAt, now))
}

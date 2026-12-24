package dashboard

// The details of one provider and the help.

import (
	"slices"
	"strings"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/status"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// details is everything known about one provider, in w columns, with bars of up
// to longest cells.
func details(p status.Provider, w, longest int, now time.Time) []line {
	// The age of the balance, or else of the subscription and its quotas.
	var read time.Time
	var balances []string
	for _, b := range p.Balances {
		balances = append(balances, status.Money(b.Total, b.Currency))
		if read.IsZero() || b.ObservedAt.Before(read) {
			read = b.ObservedAt
		}
	}
	if read.IsZero() {
		if p.Subscription != nil {
			read = p.Subscription.ObservedAt
		}
		for _, q := range p.Quotas {
			if q.ObservedAt.After(read) {
				read = q.ObservedAt
			}
		}
	}

	var head []line
	if len(balances) > 0 {
		head = append(head, textLine("balance "+strings.Join(balances, ", "), bold))
	}
	kind := status.Kind(p)
	if p.Subscription != nil && p.Subscription.State == provider.SubInactive && len(balances) > 0 {
		kind += ", no subscription"
	}
	if kind != "" {
		head = append(head, textLine(kind, plain))
	}
	if !read.IsZero() {
		head = append(head, textLine("last read "+status.Age(read, now), faint))
	}
	lines := flow(head, 4, w)

	section := func() {
		if len(lines) > 0 {
			lines = append(lines, nil)
		}
	}
	if len(p.Reads) == 0 {
		section()
		lines = append(lines, wrap("no data yet: "+p.Hint, plain, w)...)
	}

	if len(p.Quotas) > 0 {
		section()
		lines = append(lines, quotaLines(p, w, longest, now)...)
	}
	estimated, partial := false, false
	for _, s := range p.Spend {
		section()
		lines = append(lines, spendLines(s, read, w, now)...)
		estimated = estimated || s.Estimated
		for _, a := range s.Total {
			partial = partial || a.Known && a.Partial
		}
	}

	var problems []line
	for _, r := range p.Reads {
		if r.Problem != "" {
			problems = append(problems, wrap(status.Problem(r, now), colored(badRole), w)...)
		}
	}
	if problems != nil {
		section()
		lines = append(lines, problems...)
	}
	if estimated || partial {
		section()
	}
	if estimated {
		lines = append(lines, wrap(status.EstimateNote, faint, w)...)
	}
	if partial {
		lines = append(lines, wrap(status.PartialNote, faint, w)...)
	}
	return lines
}

// unknowns is what the list shows as unknown and the details leave out.
func unknowns(p status.Provider) []line {
	var lines []line
	add := func(text string) { lines = append(lines, textLine(text, plain)) }
	all := currencies(p)
	for _, currency := range all {
		of := ""
		if len(all) > 1 {
			of = " " + currency
		}
		if !slices.ContainsFunc(p.Balances, func(b store.Balance) bool { return b.Currency == currency }) {
			add("balance" + of + " " + status.Unknown)
		}
		if !slices.ContainsFunc(p.Spend, func(s status.Spend) bool { return s.Currency == currency }) {
			add("spend" + of + " " + status.Unknown)
		}
	}
	if len(all) > 0 || len(p.Quotas) > 0 || len(p.Reads) == 0 {
		return lines
	}
	switch {
	case p.Subscription != nil && p.Subscription.State == provider.SubInactive:
		add("no subscription")
	case p.Subscription != nil && p.Subscription.State == provider.SubActive:
		add("quota " + status.Unknown)
	default:
		add(status.Unknown)
	}
	return lines
}

func quotaLines(p status.Provider, w, longest int, now time.Time) []line {
	window, percent, reset := 0, 0, 0
	for _, q := range p.Quotas {
		window = max(window, width(clean(q.Window)))
		percent = max(percent, width(status.Percent(q.UsedPercent)))
		reset = max(reset, width(status.Reset(q.ResetsAt, now)))
	}
	// Window, percentage, reset and the longest age, with the spaces.
	cells := min(w-window-percent-reset-len("23h 59m ago")-8, longest)

	var lines []line
	for _, q := range p.Quotas {
		fields := []line{textLine(padRight(clean(q.Window), window), plain)}
		if cells >= minBar {
			fields = append(fields, bar(q.UsedPercent, cells))
		}
		fields = append(fields,
			textLine(padLeft(status.Percent(q.UsedPercent), percent), level(q.UsedPercent)),
			textLine(padRight(status.Reset(q.ResetsAt, now), reset), plain),
			textLine(status.Age(q.ObservedAt, now), faint))
		lines = append(lines, flow(fields, 2, w)...)
	}
	return lines
}

// spendLines is a table of the periods, or one period after the other if the
// table does not fit. The age of a row is shown if it is not that of the
// balance, at the top.
func spendLines(s status.Spend, read time.Time, w int, now time.Time) []line {
	type row struct {
		name, age string
		amounts   status.Amounts
	}
	var rows []row
	add := func(name string, amounts status.Amounts, at time.Time) {
		age := ""
		if read.IsZero() || status.Age(at, now) != status.Age(read, now) {
			age = "read " + status.Age(at, now)
		}
		rows = append(rows, row{clean(name), age, amounts})
	}
	for _, k := range s.ShownKeys() {
		add(k.Name(), k.Amounts, k.ReadAt)
	}
	add("total", s.Total, s.ReadAt)

	name := width("spend " + s.Currency)
	var column [len(status.Periods)]int
	ages := 0
	for i, days := range status.Periods {
		column[i] = width(status.PeriodName(days))
	}
	for _, r := range rows {
		name, ages = max(name, width(r.name)+2), max(ages, width(r.age))
		for i, a := range r.amounts {
			column[i] = max(column[i], width(s.Text(a)))
		}
	}
	table := name
	for _, c := range column {
		table += 3 + c
	}
	if ages > 0 {
		table += 3 + ages
	}

	title := "spend"
	if s.Currency != "USD" && s.Currency != "EUR" {
		title += " " + clean(s.Currency)
	}
	var lines []line
	if table <= w {
		header := textLine(padRight(title, name), bold)
		for i, days := range status.Periods {
			header = header.space(3).add(padRight(status.PeriodName(days), column[i]), faint)
		}
		lines = append(lines, header)
		for _, r := range rows {
			l := textLine("  "+padRight(r.name, name-2), plain)
			for i, a := range r.amounts {
				l = l.space(3).add(padRight(s.Text(a), column[i]), plain)
			}
			if r.age != "" {
				l = l.space(3).add(r.age, faint)
			}
			lines = append(lines, l)
		}
	} else {
		lines = append(lines, textLine(title, bold))
		for _, r := range rows {
			lines = append(lines, textLine("  "+r.name, plain))
			var fields []line
			for i, a := range r.amounts {
				fields = append(fields, textLine(status.PeriodName(status.Periods[i])+" "+s.Text(a), plain))
			}
			if r.age != "" {
				fields = append(fields, textLine(r.age, faint))
			}
			for _, l := range flow(fields, 2, w-4) {
				lines = append(lines, line{}.space(4).join(l))
			}
		}
	}
	if since := s.CountedSince(now.Location()); since != "" {
		lines = append(lines, wrap(since, faint, w)...)
	}
	return lines
}

var keyHelp = [][2]string{
	{"↑ ↓  j k", "select a provider, or scroll"},
	{"enter", "details of the provider"},
	{"esc", "back"},
	{"tab  1 2 3", "spend of today, 7 days or 30 days, and limits of 24h, 7 days or 30 days"},
	{"t  T", "next or previous theme, until you quit"},
	{"b", "background of the theme on or off, until you quit"},
	{"r", "read everything again"},
	{"?", "this help"},
	{"q  ctrl+c", "quit"},
}

var markHelp = [][2]string{
	{"~", "estimated from the changes of the balance"},
	{"+", "some of the spend may be missing"},
	{"?", "in a chart, a day that is not known, or only in part"},
	{"·", "in a chart, a day without spend"},
	{"blank", "in a chart, a day from before the spend was known; in a graph, a time of which nothing is known"},
	{"no bright edge", "in a graph, a time without reads: at least this was used"},
	{"!", "a source could not be read"},
	{status.Unknown, "burntop does not know: it is not zero"},
}

func help(w int) []line {
	const names = 16 // with the space after the longest
	var lines []line
	table := func(rows [][2]string) {
		for _, r := range rows {
			name := padRight(r[0], names)
			for _, l := range wrap(r[1], plain, w-names) {
				lines = append(lines, textLine(name, bold).join(l))
				name = strings.Repeat(" ", names)
			}
		}
		lines = append(lines, nil)
	}
	table(keyHelp)
	table(markHelp)
	note := "Days start at midnight UTC. Values are read again every 5 minutes, but only r asks Claude Code for its limits."
	return append(lines, wrap(note, faint, w)...)
}

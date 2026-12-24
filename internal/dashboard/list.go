package dashboard

// The list has one entry for each provider, with a row for each quota of its
// subscription and one for its pay as you go spend and balance.

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	// The longest names kept in the columns of the list.
	maxName, maxWindow = 20, 10

	minBar = 5
	// The longest bar in the details of one of several providers, or on their
	// page: elsewhere the bars use the whole window.
	maxBar = 40
	// How many days the small chart of a row shows, if not all of ChartDays,
	// and the shortest chart of the spend.
	sparkDays = 7
	// Below this width there are no limits over time and no chart of the spend.
	chartsFrom = 60
	// The narrowest place for what has no columns, next to the names.
	noteRoom = 24
)

type entry struct {
	id, name, kind string
	rows           []row
	notes          []note // what has no columns, after the rows
	hue            role   // of its spend
}

type note struct {
	text  string
	style style
	whole bool // on as many lines as it takes, not cut
}

type row struct {
	window string
	age    time.Time

	quota bool
	used  *float64 // nil is unknown
	reset time.Time

	// Of a row of pay as you go.
	spent, balance string
	days           []status.Amount // of ChartDays; nil if nothing is known about the spend
}

func newEntry(p status.Provider, period int, now time.Time) entry {
	e := entry{id: p.ID, name: cut(p.Name, maxName), kind: cut(status.Kind(p), maxName)}
	for _, q := range p.Quotas {
		e.rows = append(e.rows, row{window: cut(q.Window, maxWindow), age: q.ObservedAt, quota: true, used: q.UsedPercent, reset: q.ResetsAt})
	}
	for _, currency := range currencies(p) {
		r := row{window: "spend", spent: status.Unknown, balance: "balance " + status.Unknown}
		if i := slices.IndexFunc(p.Spend, func(s status.Spend) bool { return s.Currency == currency }); i >= 0 {
			s := p.Spend[i]
			var days [status.ChartDays]status.Amount
			count(&days, s)
			r.spent, r.days, r.age = s.Text(marked(s.Total[period])), days[:], s.ReadAt
		}
		for _, b := range p.Balances {
			if b.Currency != currency {
				continue
			}
			r.balance = status.Money(b.Total, currency) + " left"
			// The older of the two values, so that neither looks newer.
			if r.age.IsZero() || b.ObservedAt.Before(r.age) {
				r.age = b.ObservedAt
			}
		}
		e.rows = append(e.rows, r)
	}

	if len(e.rows) == 0 {
		switch {
		case len(p.Reads) == 0:
			e.notes = []note{{text: "no data yet: " + p.Hint, whole: true}}
		case p.Subscription != nil && p.Subscription.State == provider.SubInactive:
			e.notes = []note{{text: "no subscription"}}
		case p.Subscription != nil && p.Subscription.State == provider.SubActive:
			e.rows = []row{{window: "quota", quota: true}}
		default:
			e.notes = []note{{text: status.Unknown}}
		}
	}
	var failures []string
	for _, r := range p.Reads {
		if r.Problem != "" {
			failures = append(failures, status.Failure(r))
		}
	}
	if len(failures) > 0 {
		text := failures[0]
		if more := len(failures) - 1; more > 0 {
			text += fmt.Sprintf(" (+%d more)", more)
		}
		e.notes = append(e.notes, note{text: text, style: colored(badRole)})
	}
	return e
}

// currencies returns those of the spend and of the balances.
func currencies(p status.Provider) []string {
	var all []string
	for _, s := range p.Spend {
		all = append(all, s.Currency)
	}
	for _, b := range p.Balances {
		all = append(all, b.Currency)
	}
	slices.Sort(all)
	return slices.Compact(all)
}

// columns is how wide each part of a row is.
type columns struct {
	name, kind, window, percent, reset, spent, period, balance, body, age, bar int
	// The small chart: how many days it shows, how many cells each has, how
	// wide it is and how far from the spend. No days if there is no chart.
	days, each, picture, gap int
	// split puts the balance on a line of its own; stacked gives up on the
	// columns, for a narrow window.
	split, stacked bool
}

// quotaText and spendText are the values of a row, after its picture.
func (c columns) quotaText() int {
	if c.percent == 0 {
		return 0
	}
	return c.percent + 2 + c.reset
}

func (c columns) spendText() int {
	switch {
	case c.spent == 0:
		return 0
	case c.split:
		return max(c.spent+1+c.period, c.balance)
	}
	return c.spent + 1 + c.period + 3 + c.balance
}

// The space between a small chart and its values: of a few days, and of all of
// them, which line up with the bars.
const sparkGap, barGap = 3, 2

func measure(entries []entry, inner, screen int, now time.Time) columns {
	var c columns
	// As wide as the longest, so that nothing moves with the period.
	for _, days := range status.Periods {
		c.period = max(c.period, width(status.PeriodName(days)))
	}
	for _, e := range entries {
		c.name, c.kind = max(c.name, width(e.name)), max(c.kind, width(e.kind))
		for _, r := range e.rows {
			c.window, c.age = max(c.window, width(r.window)), max(c.age, width(shortAge(r.age, now)))
			if r.quota {
				c.percent = max(c.percent, width(status.Percent(r.used)))
				c.reset = max(c.reset, width(shortReset(r.reset, now)))
			} else {
				c.spent, c.balance = max(c.spent, width(r.spent)), max(c.balance, width(r.balance))
			}
		}
	}
	// What is left for pictures and values, between the names and the age.
	room := inner - c.indent() - c.window - 2 - 2 - c.age
	c.split = room < c.spendText()
	c.stacked = room < max(c.quotaText(), c.spendText()) || inner-c.indent() < noteRoom
	if c.stacked {
		// The names are on a line above: only the bar shares the line.
		c.bar = inner - 2 - c.window - 2 - 2 - c.quotaText() - 2 - c.age
	} else {
		c.bar, c.body = room-c.quotaText()-2, room
	}
	if c.bar < minBar {
		c.bar = 0
	}
	// The charts go first, then the bars.
	if c.stacked || screen < chartsFrom || c.bar == 0 || c.spent == 0 {
		return c
	}
	// All the days, under bars as wide as them, or else the last ones.
	if long := room - barGap - max(c.quotaText(), c.spendText()); long >= status.ChartDays {
		c.bar, c.picture, c.gap = long, long, barGap
		c.days, c.each = status.ChartDays, long/status.ChartDays
	} else if each := min((room-sparkGap-c.spendText())/sparkDays, 3); each > 0 {
		c.days, c.each, c.picture, c.gap = sparkDays, each, sparkDays*each, sparkGap
	}
	return c
}

// indent is where the rows start, after the names.
func (c columns) indent() int { return 2 + c.name + 1 + c.kind + 2 }

// entries lays out the list. It also returns where the selected entry starts
// and ends.
func (m *model) entries(inner int, spaced bool, now time.Time) (lines []line, from, to int) {
	var all []entry
	for _, p := range m.providers {
		e := newEntry(p, m.period, now)
		e.hue = hue(m.ranks[p.ID])
		all = append(all, e)
	}
	period := status.PeriodName(status.Periods[m.period])
	c := measure(all, inner, m.width, now)
	for i, e := range all {
		if i > 0 && spaced {
			lines = append(lines, nil)
		}
		selected := i == m.cursor
		if selected {
			from = len(lines)
		}
		if c.stacked {
			lines = append(lines, stacked(e, c, selected, period, inner, now)...)
		} else {
			lines = append(lines, inColumns(e, c, selected, period, inner, now)...)
		}
		if selected {
			to = len(lines)
		}
	}
	return lines, from, to
}

func marker(selected bool) (string, style) {
	if selected {
		return "▌ ", heading
	}
	return "  ", plain
}

// balanceText adds the balance of a row, with its last word dim.
func balanceText(l line, text string) line {
	if amount, found := strings.CutSuffix(text, " left"); found {
		return l.add(amount, plain).add(" left", faint)
	}
	return l.add(text, plain)
}

func inColumns(e entry, c columns, selected bool, period string, inner int, now time.Time) []line {
	// The first line of the entry has the names, the others leave room.
	named := false
	start := func() line {
		if named {
			return line{}.space(c.indent())
		}
		named = true
		mark, s := marker(selected)
		return textLine(mark, s).add(padRight(e.name, c.name), s).space(1).add(padRight(e.kind, c.kind), plain).space(2)
	}

	var lines []line
	for _, r := range e.rows {
		l := start().add(padRight(r.window, c.window), plain).space(2)
		var body, below line
		if r.quota {
			if c.bar > 0 {
				body = bar(r.used, c.bar).space(2)
			}
			body = body.add(padLeft(status.Percent(r.used), c.percent), level(r.used)).space(2).add(shortReset(r.reset, now), plain)
		} else {
			if c.days > 0 {
				var picture line
				if r.days != nil {
					picture = sparkline(r.days[status.ChartDays-c.days:], c.each, e.hue)
				}
				body = picture.pad(c.picture).space(c.gap)
			}
			body = body.add(padLeft(r.spent, c.spent), bold).space(1).add(padRight(period, c.period), faint)
			if c.split {
				below = balanceText(line{}.space(c.indent()+c.window+2), r.balance)
			} else {
				body = balanceText(body.space(3), padLeft(r.balance, c.balance))
			}
		}
		l = l.join(body.pad(c.body)).space(2).add(padLeft(shortAge(r.age, now), c.age), faint)
		lines = append(lines, l)
		if below != nil {
			lines = append(lines, below)
		}
	}
	for _, n := range e.notes {
		room := inner - c.indent()
		if n.whole {
			for _, part := range wrap(n.text, n.style, room) {
				lines = append(lines, start().join(part))
			}
		} else {
			lines = append(lines, start().join(textLine(n.text, n.style).fit(room)))
		}
	}
	return lines
}

// stacked lays out an entry for a narrow window: the names, then the values
// under them.
func stacked(e entry, c columns, selected bool, period string, inner int, now time.Time) []line {
	mark, s := marker(selected)
	lines := []line{textLine(mark, s).add(e.name, s).space(2).add(e.kind, plain)}
	for _, r := range e.rows {
		var l line
		// Aligned names and wide spaces only if there is room for them.
		for _, room := range []struct{ window, gap int }{{c.window, 2}, {0, 2}, {0, 1}} {
			l = line{}.space(2)
			if r.quota {
				l = l.add(padRight(r.window, room.window), plain).space(room.gap)
				if c.bar > 0 {
					l = l.join(bar(r.used, c.bar)).space(room.gap)
				}
				l = l.add(status.Percent(r.used), level(r.used)).space(room.gap).add(shortReset(r.reset, now), plain)
			} else {
				l = l.add("spend", plain).space(room.gap).add(r.spent+" "+period, plain)
			}
			l = l.space(room.gap).add(shortAge(r.age, now), faint)
			if l.width() <= inner {
				break
			}
		}
		lines = append(lines, l)
		if !r.quota {
			left, found := strings.CutSuffix(r.balance, " left")
			if !found {
				left = status.Unknown
			}
			lines = append(lines, line{}.space(2).add("left ", plain).space(2).add(left, plain))
		}
	}
	for _, n := range e.notes {
		if n.whole {
			for _, part := range wrap(n.text, n.style, inner-2) {
				lines = append(lines, line{}.space(2).join(part))
			}
		} else {
			lines = append(lines, line{}.space(2).add(n.text, n.style))
		}
	}
	for i := range lines {
		lines[i] = lines[i].fit(inner)
	}
	return lines
}

// level is the style of the number that says how much is used.
func level(used *float64) style {
	if used == nil {
		return plain
	}
	// As the number is shown.
	switch shown := math.RoundToEven(*used); {
	case shown >= 90:
		return style{role: badRole, bold: true}
	case shown >= 70:
		return style{role: warnRole, bold: true}
	}
	return style{role: limitRole, bold: true}
}

// bar shows the used part of w cells. Its colour changes along it, getting
// closer to the limit. An unknown use has no bar.
func bar(used *float64, w int) line {
	if used == nil {
		return line{}.space(w)
	}
	full := min(max(int(math.Round(*used/100*float64(w))), 0), w)
	var l line
	drawn := 0
	// Where each colour ends, in cells: rounded down, so that a short bar has all
	// of them.
	for _, part := range []struct {
		end   int
		color role
	}{{7 * w / 10, limitRole}, {9 * w / 10, warnRole}, {w, badRole}} {
		if n := min(part.end, full) - drawn; n > 0 {
			l = l.add(strings.Repeat("■", n), colored(part.color))
			drawn += n
		}
	}
	if full < w {
		l = l.add(strings.Repeat("■", w-full), track)
	}
	return l
}

func shortReset(at, now time.Time) string {
	if at.After(now) {
		return status.Span(at.Sub(now))
	}
	return status.Reset(at, now)
}

func shortAge(at, now time.Time) string {
	switch {
	case at.IsZero():
		return "never"
	case now.Sub(at) < time.Minute:
		return "now"
	}
	return status.Span(now.Sub(at))
}

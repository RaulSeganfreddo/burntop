package dashboard

// The chart of the spend. A day that is not known is a "?", a day without spend
// a "·": neither can be taken for a small amount. The days before a spend was
// first known are not counted, and a day with nothing counted is blank.

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	unknownDay = "?"
	noSpend    = "·"
	square     = "■"
	// The lowest chart, and the widest column.
	minChartRows, maxColumn = 3, 11
)

var blocks = []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}

// unknown tells whether nothing can be said of a day. No spend is not known to
// be zero if some can be missing.
func unknown(day status.Amount) bool {
	return !day.Known || day.Value <= 0 && day.Partial
}

// blank tells whether no spend is counted in a day.
func blank(day status.Amount) bool { return !day.Known && !day.Partial }

// sparkline is the small chart of a row, on its own scale, with each cells for
// each day, in the colour of its provider.
func sparkline(days []status.Amount, each int, hue role) line {
	var top money.Micros
	for _, d := range days {
		if d.Known {
			top = max(top, d.Value)
		}
	}
	var out line
	for _, d := range days {
		cell, s := "", colored(hue)
		switch {
		case blank(d):
			out = out.space(each)
			continue
		case unknown(d):
			cell, s = unknownDay, plain
		case d.Value <= 0:
			cell, s = noSpend, faint
		default:
			// Any spend takes at least one step.
			cell = blocks[min(max(int(float64(d.Value)/float64(top)*8+0.999), 1), 8)-1]
		}
		out = out.add(strings.Repeat(cell, each), s)
	}
	return out
}

// total is the spend of all providers in one currency.
type total struct {
	status.Spend // Estimated if a part of the total of the period is
	// estimated tells the same of each day.
	estimated [status.ChartDays]bool
	// missing is set for the days that lack more than an estimate does by itself.
	missing [status.ChartDays]bool
	parts   []part // whose spend it is, in the order they are stacked
	late    []late
	others  []string
	found   bool
}

// part is what one provider spent in each day.
type part struct {
	name string
	rank int // its place among the providers with a spend
	days [status.ChartDays]money.Micros
}

// late is a provider whose spend is not counted in all the days.
type late struct {
	name  string
	first int       // the first day that counts, or ChartDays if none does
	since time.Time // when it was first known
}

// ranks numbers the providers that have a spend, in the order given: that of
// the configuration, so that nothing changes colour when the list changes.
func ranks(providers []status.Provider) map[string]int {
	out := map[string]int{}
	for _, p := range providers {
		if len(p.Spend) > 0 {
			out[p.ID] = len(out)
		}
	}
	return out
}

// hue is the colour of the provider of that rank. After three of them they
// share the colour of the text.
func hue(rank int) role {
	if own := []role{spendRole, spend2Role, spend3Role}; rank < len(own) {
		return own[rank]
	}
	return textRole
}

// count adds to days those of s, from the first that it knows, which it
// returns. The spend since the first read ever is not known before that day, and
// that of a key never read is not known at all. A gap later on is unknown, and
// stays in the chart.
func count(days *[status.ChartDays]status.Amount, s status.Spend) (first int, since time.Time) {
	if i := slices.IndexFunc(s.Daily[:], func(a status.Amount) bool { return !a.Since.IsZero() }); i >= 0 {
		first, since = i, s.Daily[i].Since
	} else if s.ReadAt.IsZero() {
		first = status.ChartDays
	}
	for i := first; i < status.ChartDays; i++ {
		sum(&days[i], s.Daily[i])
	}
	return first, since
}

// uncounted says whose spend is missing from some of the last shown days.
func (t total) uncounted(shown int) []string {
	var since, names, never []string
	for _, l := range t.late {
		switch {
		case l.first == status.ChartDays:
			never = append(never, l.name)
		// Also if it is the first day shown, which is known only in part.
		case l.first >= status.ChartDays-shown:
			date := l.since.UTC().Format("2 Jan")
			if since == nil {
				since = append(since, l.name+" is counted from "+date)
			} else {
				since = append(since, l.name+" from "+date)
			}
			names = append(names, l.name)
		}
	}
	var out []string
	if since != nil {
		whose := "it"
		if len(names) > 1 {
			whose = "they"
		}
		out = append(out, strings.Join(since, ", ")+": what "+whose+" cost before is not known")
	}
	switch len(never) {
	case 0:
	case 1:
		out = append(out, never[0]+" is not counted: what it cost is not known")
	default:
		out = append(out, strings.Join(never, ", ")+" are not counted: what they cost is not known")
	}
	return out
}

// chartTotal adds up the spend in one currency: that of the selected provider,
// or else the first. Amounts in different currencies are never added.
func (m *model) chartTotal() total {
	var all []string
	for _, p := range m.providers {
		for _, s := range p.Spend {
			all = append(all, s.Currency)
		}
	}
	if len(all) == 0 {
		return total{}
	}
	slices.Sort(all)
	all = slices.Compact(all)
	currency := all[0]
	if m.cursor < len(m.providers) && len(m.providers[m.cursor].Spend) > 0 {
		currency = m.providers[m.cursor].Spend[0].Currency
	}

	t := total{Spend: status.Spend{Currency: currency}, found: true}
	t.others = slices.DeleteFunc(all, func(c string) bool { return c == currency })
	for _, p := range m.providers {
		for _, s := range p.Spend {
			if s.Currency != currency {
				continue
			}
			// An estimate that is not known adds nothing to mark.
			t.Estimated = t.Estimated || s.Estimated && s.Total[m.period].Known
			for i, a := range s.Total {
				sum(&t.Total[i], a)
			}
			first, since := count(&t.Daily, s)
			own := part{name: cut(p.Name, maxName), rank: m.ranks[p.ID]}
			for i := first; i < status.ChartDays; i++ {
				day := marked(s.Daily[i])
				t.estimated[i] = t.estimated[i] || s.Estimated && day.Known
				t.missing[i] = t.missing[i] || !day.Known || day.Partial && !s.Estimated
				if day.Known {
					own.days[i] = day.Value
				}
			}
			if first < status.ChartDays {
				t.parts = append(t.parts, own)
			}
			if first > 0 || !since.IsZero() {
				t.late = append(t.late, late{cut(p.Name, maxName), first, since})
			}
		}
	}
	slices.SortStableFunc(t.parts, func(a, b part) int { return cmp.Compare(a.rank, b.rank) })
	return t
}

// marked makes partial an amount that is known only from some time on. Only the
// details have room to say from when.
func marked(a status.Amount) status.Amount {
	a.Partial = a.Partial || !a.Since.IsZero()
	return a
}

// sum adds a to the total. What is unknown of one part is missing from it.
func sum(total *status.Amount, a status.Amount) {
	a = marked(a)
	if a.Known {
		total.Value += a.Value
		total.Known = true
	}
	total.Partial = total.Partial || a.Partial || !a.Known
}

// legend names the colours of the columns. Providers that share one have one
// name, if they are more than one.
func (t total) legend() []line {
	var all []line
	for i, p := range t.parts {
		name := p.name
		if hue(p.rank) == textRole && i < len(t.parts)-1 {
			name = "others"
		}
		all = append(all, textLine(square, colored(hue(p.rank))).add(" "+name, plain))
		if name == "others" {
			break
		}
	}
	return all
}

// spendBox draws the chart of the spend of the last days in a box of h lines,
// with its total in the frame. It returns nothing if it cannot be drawn.
func (m *model) spendBox(t total, w, h int) []line {
	period := status.Periods[m.period]
	shown := max(period, sparkDays)
	inner := w - 4
	var notes []line
	for _, text := range t.uncounted(shown) {
		notes = append(notes, wrap(text, faint, inner)...)
	}

	currency := ""
	if len(t.others) > 0 {
		currency = ", " + t.Currency + " (also " + strings.Join(t.others, ", ") + ")"
	}
	amount := t.Text(t.Total[m.period]) + " " + status.PeriodName(period)
	// Without colours there is nothing to explain.
	colors := m.look().theme != nil
	var legend []line
	if colors {
		legend = t.legend()
	}

	// The periods are in the first line of the screen, if there is one.
	title := textLine("spend per day (UTC)"+currency, bold)
	var note line
	if m.height >= headerFrom {
		note = textLine(amount, bold)
		if with := flow(legend, 2, inner); len(with) == 1 && title.width()+with[0].width()+3+note.width()+9 <= w {
			note, legend = with[0].space(3).join(note), nil
		} else if title.width()+note.width()+9 > w {
			title, note = textLine("spend"+currency+": "+amount, bold), nil
		}
	} else {
		title, note = textLine("spend"+currency+": "+amount, bold), m.periods()
	}
	below := flow(legend, 2, inner)

	// Without the edges, the line of the dates and the one above the columns.
	rows := h - 4 - len(notes) - len(below)
	if rows < minChartRows {
		rows, below = rows+len(below), nil
	}
	if rows < minChartRows {
		return nil
	}
	body := t.columns(shown, period, rows, inner, m.opts.now(), colors)
	if body == nil {
		return nil
	}
	body = append(append(body, below...), notes...)
	return box(title, note, body, w, spendRole, false, false)
}

// scale returns the amount at the top of a chart of the last shown days, the
// labels of its lines and how wide they are. The first line is above the scale.
func (t total) scale(shown, rows int) (top money.Micros, labels []string, wide int) {
	var highest money.Micros
	for _, d := range t.Daily[status.ChartDays-shown:] {
		if d.Known {
			highest = max(highest, d.Value)
		}
	}
	top = roundUp(highest)
	labels = make([]string, rows+1)
	labels[rows] = status.Money(0, t.Currency)
	if highest > 0 {
		labels[1], labels[1+rows/2] = status.Money(top, t.Currency), status.Money(top/2, t.Currency)
	}
	for _, l := range labels {
		wide = max(wide, width(l))
	}
	return top, labels, wide
}

// amounts returns what to write above the columns of the last shown days, or
// nothing if one of them does not fit.
func (t total) amounts(shown, pitch int) []string {
	out := make([]string, shown)
	for i := range out {
		day := status.ChartDays - shown + i
		a := t.Daily[day]
		if !a.Known || a.Value <= 0 {
			continue
		}
		// An estimate is not exact anyway.
		a.Partial = t.missing[day]
		out[i] = status.Spend{Currency: t.Currency, Estimated: t.estimated[day]}.Text(a)
		if width(out[i]) >= pitch {
			return make([]string, shown)
		}
	}
	return out
}

// owners tells which of the values colours each cell of a column, from the
// bottom, by their share of it. Each spend gets a cell, while there are enough.
func owners(values []money.Micros, cells int) []int {
	var spent []int
	for i, v := range values {
		if v > 0 {
			spent = append(spent, i)
		}
	}
	if len(spent) > cells {
		// The largest, still in their order.
		slices.SortStableFunc(spent, func(a, b int) int { return cmp.Compare(values[b], values[a]) })
		spent = spent[:cells]
		slices.Sort(spent)
	}
	var sum, below float64
	for _, i := range spent {
		sum += float64(values[i])
	}
	out := make([]int, 0, cells)
	for n, i := range spent {
		below += float64(values[i])
		end := int(math.Round(below / sum * float64(cells)))
		end = min(max(end, len(out)+1), cells-(len(spent)-n-1))
		for len(out) < end {
			out = append(out, i)
		}
	}
	return out
}

// braille is a cell of dots, with that many of four lit from the bottom on each
// side.
func braille(left, right int) string {
	lit := [2][5]rune{{0, 0x40, 0x44, 0x46, 0x47}, {0, 0x80, 0xa0, 0xb0, 0xb8}}
	return string(0x2800 + lit[0][min(max(left, 0), 4)] + lit[1][min(max(right, 0), 4)])
}

// columns draws a column of dots for each of the last shown days in w columns,
// with the scale on the left, the amounts above if they fit and the dates
// below. Each provider has its colour in them, faded in the days outside the
// period. It returns rows+2 lines, or nothing if the days do not fit.
func (t total) columns(shown, period, rows, w int, now time.Time, colors bool) []line {
	days := t.Daily[status.ChartDays-shown:]
	top, labels, labelWidth := t.scale(shown, rows)
	pitch := (w - labelWidth - 1) / shown
	if pitch < 1 {
		return nil
	}
	// The days are evenly spaced, from the scale on.
	left := labelWidth + 1
	w = left + pitch*shown
	above := t.amounts(shown, pitch)
	gap := 1
	if pitch >= 4 {
		gap = 2
	}
	thick := min(max(pitch-gap, 1), maxColumn)

	// How many dots each column has, and who colours its cells.
	dots, owner := make([]int, shown), make([][]int, shown)
	values := make([]money.Micros, len(t.parts))
	for i, d := range days {
		if !d.Known || d.Value <= 0 {
			continue
		}
		// Any spend takes at least one dot.
		dots[i] = min(max(int(math.Round(float64(d.Value)/float64(top)*float64(4*rows))), 1), 4*rows)
		for j, p := range t.parts {
			values[j] = p.days[status.ChartDays-shown+i]
		}
		owner[i] = owners(values, (dots[i]+3)/4)
	}

	lines := make([]line, 0, rows+2)
	for r, label := range labels {
		l := textLine(padLeft(label, labelWidth), faint).space(left - labelWidth)
		below := rows - r // the cells of a column under this line
		for i, d := range days {
			lit := i >= shown-period
			hueOf, amount := faint, faint
			if lit {
				hueOf, amount = plain, bold
			}
			cells := (dots[i] + 3) / 4
			cell, s := "", hueOf
			switch {
			case cells > below:
				cell = strings.Repeat(braille(dots[i]-4*below, dots[i]-4*below), thick)
				if below < len(owner[i]) && (lit || colors) {
					// A bright edge on a faded body.
					s = style{role: hue(t.parts[owner[i][below]].rank), faded: colors && lit && below < cells-1, away: !lit}
				}
			case cells > 0 && cells == below:
				cell, s = above[i], amount
			case r == rows && blank(d):
			case r == rows && unknown(d):
				cell = unknownDay
			case r == rows && d.Value <= 0:
				cell = noSpend
			}
			if cell == "" {
				l = l.space(pitch)
				continue
			}
			before := (pitch - width(cell)) / 2
			l = l.space(before).add(cell, s).space(pitch - before - width(cell))
		}
		lines = append(lines, l)
	}
	return append(lines, dates(shown, pitch, w, now))
}

// dates names the days under their columns, as many as there is room for, from
// the last one back.
func dates(shown, pitch, w int, now time.Time) line {
	layout := "2 Jan"
	if shown == sparkDays {
		layout = "Mon 2"
	}
	// Room for a date and a space around it.
	const room = 8
	every := (room + pitch - 1) / pitch

	type label struct {
		from int
		text string
	}
	var all []label
	free := w // where the label on the right starts
	for i := shown - 1; i >= 0; i -= every {
		text := "today"
		if i < shown-1 {
			text = now.UTC().AddDate(0, 0, i+1-shown).Format(layout)
		}
		from := min(max(w-(shown-i)*pitch+(pitch-width(text))/2, 0), w-width(text))
		if from < 0 || from+width(text) >= free && free < w {
			continue
		}
		all = append(all, label{from, text})
		free = from
	}
	var l line
	for _, d := range slices.Backward(all) {
		l = l.space(d.from-l.width()).add(d.text, faint)
	}
	return l
}

// roundUp returns the next round amount, which halves well.
func roundUp(m money.Micros) money.Micros {
	for unit := money.Micros(10); ; unit *= 10 {
		for _, n := range []money.Micros{10, 15, 20, 25, 30, 40, 50, 60, 80, 100} {
			if n*unit >= m || unit > 1<<50 {
				return n * unit
			}
		}
	}
}

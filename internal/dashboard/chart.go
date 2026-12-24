package dashboard

// The charts of the spend. A day that is not known is a "?", a day without
// spend a "·": neither can be taken for a small amount.

import (
	"slices"
	"strings"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	unknownDay = "?"
	noSpend    = "·"
	// The height of the chart at the bottom. Odd, so that one line is the
	// middle of the scale.
	minChartRows, maxChartRows = 3, 7
)

var blocks = []string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}

// steps is how many eighths of a cell the value takes, when top takes cells of
// them. Any spend takes at least one.
func steps(value, top money.Micros, cells int) int {
	full := 8 * cells
	return min(max(int((float64(value)/float64(top))*float64(full)+0.999), 1), full)
}

// unknown tells whether nothing can be said of a day. No spend is not known to
// be zero if some can be missing.
func unknown(day status.Amount) bool {
	return !day.Known || day.Value <= 0 && day.Partial
}

// sparkline is the small chart of a row, on its own scale.
func sparkline(days []status.Amount) line {
	var top money.Micros
	for _, d := range days {
		if d.Known {
			top = max(top, d.Value)
		}
	}
	var out strings.Builder
	for _, d := range days {
		switch {
		case unknown(d):
			out.WriteString(unknownDay)
		case d.Value <= 0:
			out.WriteString(noSpend)
		default:
			out.WriteString(blocks[steps(d.Value, top, 1)-1])
		}
	}
	return textLine(out.String(), colored(cyan))
}

// total is the spend of all providers in one currency.
type total struct {
	status.Spend // Estimated if a part of the total of the period is
	others       []string
	found        bool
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
			for i, a := range s.Daily {
				sum(&t.Daily[i], a)
			}
		}
	}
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

// chartBox frames the chart of the last days, with those of the period in
// sight. It returns nothing if it cannot be drawn.
func (m *model) chartBox(w, rows int) []line {
	t := m.chartTotal()
	if !t.found {
		return nil
	}
	body := bars(t, status.Periods[m.period], rows, w-4)
	if body == nil {
		return nil
	}
	title := textLine("spend per day", bold)
	if len(t.others) > 0 {
		title = title.add(", "+t.Currency+" (also "+strings.Join(t.others, ", ")+")", bold)
	}
	title = title.add(": "+t.Text(t.Total[m.period]), bold)

	var periods line
	for i, days := range status.Periods {
		if i > 0 {
			periods = periods.space(2)
		}
		if i == m.period {
			periods = periods.add("["+status.PeriodName(days)+"]", bold)
		} else {
			periods = periods.add(status.PeriodName(days), faint)
		}
	}
	return box(title, periods, body, w, false, false)
}

// bars draws one column for each day in w columns, with the scale on the left.
func bars(t total, highlighted, rows, w int) []line {
	var highest money.Micros
	for _, d := range t.Daily {
		if d.Known {
			highest = max(highest, d.Value)
		}
	}
	top := roundUp(highest)
	labels := make([]string, rows)
	labels[rows-1] = status.Money(0, t.Currency)
	if highest > 0 {
		labels[0], labels[rows/2] = status.Money(top, t.Currency), status.Money(top/2, t.Currency)
	}
	labelWidth := 0
	for _, l := range labels {
		labelWidth = max(labelWidth, width(l))
	}
	column := min((w-labelWidth-1)/status.ChartDays, 3)
	if column < 1 {
		return nil
	}
	thick := max(column-1, 1)

	lines := make([]line, rows)
	for r := range lines {
		l := textLine(padLeft(labels[r], labelWidth), faint).space(1)
		below := 8 * (rows - 1 - r) // the eighths of the lines under this one
		for i, d := range t.Daily {
			s := faint
			if i >= status.ChartDays-highlighted {
				s = colored(cyan)
			}
			cell, used := "", 1
			switch {
			case unknown(d) && r == rows-1:
				cell = unknownDay
			case d.Known && d.Value <= 0 && r == rows-1:
				cell = noSpend
			case d.Known && d.Value > 0 && steps(d.Value, top, rows) > below:
				cell, used = strings.Repeat(blocks[min(steps(d.Value, top, rows)-below, 8)-1], thick), thick
			default:
				used = 0
			}
			l = l.add(cell, s).space(column - used)
		}
		lines[r] = l
	}
	return lines
}

// roundUp returns the next round amount, which halves well.
func roundUp(m money.Micros) money.Micros {
	for unit := money.Micros(100); ; unit *= 10 {
		for _, n := range []money.Micros{1, 2, 4, 6, 8, 10} {
			if n*unit >= m || unit > 1<<50 {
				return n * unit
			}
		}
	}
}

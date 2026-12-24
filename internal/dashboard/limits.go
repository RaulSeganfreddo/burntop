package dashboard

// The graphs of the limits over time, one box for each quota.

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	// The narrowest box in which a graph and its names can be read, and the
	// lowest one.
	minLimitWidth, minLimitHeight = 24, 9
)

// limit is one quota of a provider.
type limit struct {
	provider int // its place in the list
	quota    int
}

// limits returns the quotas that have a box in w columns: all of them, or as
// many as fit, with those of the selected provider among them.
func (m *model) limits(w int) []limit {
	var all []limit
	for i, p := range m.providers {
		for j := range p.Quotas {
			all = append(all, limit{i, j})
		}
	}
	fit := w / minLimitWidth
	if len(all) <= fit {
		return all
	}
	other := func(l limit) int {
		if l.provider == m.cursor {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(all, func(a, b limit) int { return cmp.Compare(other(a), other(b)) })
	all = all[:fit]
	slices.SortFunc(all, func(a, b limit) int {
		return cmp.Or(cmp.Compare(a.provider, b.provider), cmp.Compare(a.quota, b.quota))
	})
	return all
}

// limitBoxes puts the boxes side by side, in h lines.
func (m *model) limitBoxes(all []limit, w, h int) []line {
	out := make([]line, h)
	each := w / len(all)
	for i, l := range all {
		wide := each
		if i == 0 {
			wide = w - each*(len(all)-1)
		}
		p := m.providers[l.provider]
		var use []status.Use
		if l.quota < len(p.History) {
			use = p.History[l.quota]
		}
		for n, part := range m.limitBox(p, l.quota, use, wide, h) {
			out[n] = out[n].join(part)
		}
	}
	return out
}

// limitBox is the graph of one quota over the period, with what is used now in
// the frame.
func (m *model) limitBox(p status.Provider, quota int, use []status.Use, w, h int) []line {
	q := p.Quotas[quota]
	note := textLine(status.Percent(q.UsedPercent), level(q.UsedPercent))
	// The number stays, whatever the names are.
	window := cut(q.Window, max(min(maxWindow, w-9-note.width()), 1))
	// What the frame leaves to the name of the provider.
	room := w - 9 - note.width() - width(window) - 1
	name := textLine(window, bold)
	if room > 1 {
		name = textLine(cut(p.Name, room)+" "+window, bold)
	}

	days := status.Periods[m.period]
	since, short := status.PeriodName(days)+" ago", status.PeriodName(days)
	if days == 1 {
		since, short = "24h ago", "24h"
	}
	now := m.opts.now()
	inner := w - 4
	body := graph(use, now.Add(-time.Duration(days)*24*time.Hour), now, inner, h-3)
	if body.empty {
		text := cut("no reads in "+short, inner)
		body.lines[len(body.lines)/2] = line{}.space((inner-width(text))/2).add(text, faint)
	}
	axis := textLine(since, faint).space(inner-width(since)-len("now")).add("now", faint)
	return box(name, note, append(body.lines, axis), w, limitRole, false, false)
}

type drawn struct {
	lines []line
	empty bool // nothing is known of the time it covers
}

// graph draws how much was used from from to to, in dots: two values for each
// of w cells, on a scale from 0 to 100% of rows cells. The top edge of what was
// read is bright, the rest faded, and what is not known is blank.
func graph(use []status.Use, from, to time.Time, w, rows int) drawn {
	n := 2 * w
	// In milliseconds, which leave room to multiply them.
	span := to.Sub(from).Milliseconds()
	value, read, known := make([]float64, n), make([]bool, n), make([]bool, n)
	out := drawn{empty: true}
	for _, u := range use {
		if !u.To.After(from) || u.From.After(to) {
			continue
		}
		// The columns that it touches: a read at this very moment is in the last.
		first := min(int(max(u.From.Sub(from).Milliseconds(), 0)*int64(n)/span), n-1)
		end := int((min(u.To.Sub(from).Milliseconds(), span)*int64(n) + span - 1) / span)
		for c := first; c < end; c++ {
			switch {
			// What was read counts more than what only tells the least.
			case !u.Held && (!read[c] || u.Percent > value[c]):
				value[c], read[c], known[c] = u.Percent, true, true
			case u.Held && !read[c]:
				value[c], known[c] = max(value[c], u.Percent), true
			}
		}
	}
	dots := make([]int, n)
	for c := range dots {
		if known[c] {
			// A read of nothing used still has its dot: blank is unknown.
			out.empty = false
			dots[c] = min(max(int(math.Round(value[c]/100*float64(4*rows))), 1), 4*rows)
		}
	}

	for r := range rows {
		base := 4 * (rows - 1 - r) // dots under this line
		s := colored(limitRole)
		switch height := 100 * (float64(rows-r) - 0.5) / float64(rows); {
		case height >= 90:
			s = colored(badRole)
		case height >= 70:
			s = colored(warnRole)
		}
		var l line
		var cells strings.Builder
		current := s
		flush := func() {
			if cells.Len() > 0 {
				l = l.add(cells.String(), current)
				cells.Reset()
			}
		}
		for c := 0; c < n; c += 2 {
			left, right := dots[c]-base, dots[c+1]-base
			cell, look := " ", current
			if left > 0 || right > 0 {
				tallest := max(dots[c], dots[c+1])
				edge := 0
				for i := c; i < c+2; i++ {
					if read[i] {
						edge = max(edge, dots[i])
					}
				}
				cell, look = braille(left, right), s
				look.faded = edge <= base || tallest > base+4
			}
			if look != current {
				flush()
				current = look
			}
			cells.WriteString(cell)
		}
		flush()
		out.lines = append(out.lines, l)
	}
	return out
}

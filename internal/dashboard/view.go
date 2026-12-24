package dashboard

// What goes where in the window. It never gets more lines than it has, nor a
// line wider than it is.

import (
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	// Below these there are no frames.
	frameWidth, frameHeight = 24, 3
	// How many lines a long message can take at the bottom.
	maxFooter = 3
	// A lower window has no first line.
	headerFrom = 16
	// From this width on, the details are beside the list.
	besideFrom = 140
	// How high the limits or the spend stay when the details are long.
	comfortChart = 12
	// From this height under the list there are the limits as well as the
	// spend, and from spendFrom the spend alone.
	limitsFrom, spendFrom = 20, 8
)

// View implements tea.Model.
func (m *model) View() tea.View {
	k := m.look()
	lines := m.lines()
	// A background is painted in every cell of the window.
	if lines != nil && k.background && k.theme != nil && k.theme.code == nil {
		lines = fill(lines, m.height)
		for i := range lines {
			lines[i] = lines[i].pad(m.width)
		}
	}
	var out []string
	for _, l := range lines {
		out = append(out, l.render(k))
	}
	v := tea.NewView(strings.Join(out, "\n"))
	v.AltScreen = true
	return v
}

// lines is the screen.
func (m *model) lines() []line {
	if m.width <= 0 || m.height <= 0 {
		return nil
	}
	w, h := m.width, m.height
	var header, footer []line
	told := false // that a refresh is running
	if h >= headerFrom {
		var l line
		l, told = m.header(w)
		header = []line{l}
		h--
	}
	if m.height >= frameHeight {
		footer = m.footer(w, min(max(m.height/4, 1), maxFooter), told)
		h -= len(footer)
	}

	var lines []line
	switch {
	case m.screen == detailScreen && m.cursor < len(m.providers):
		p := m.providers[m.cursor]
		lines = m.page(textLine(p.Name, bold), w, h, func(inner int) []line { return details(p, inner, maxBar, m.opts.now()) })
	case m.screen == helpScreen:
		lines = m.page(textLine("help", bold), w, h, help)
	default:
		lines = m.list(w, h)
	}
	if footer != nil {
		lines = append(fill(lines, h), footer...)
	}
	lines = append(header, lines...)
	for i := range lines {
		lines[i] = lines[i].fit(w)
	}
	return lines
}

// periods names the periods of the spend, with the chosen one in brackets.
func (m *model) periods() line {
	var l line
	for i, days := range status.Periods {
		if i > 0 {
			l = l.space(2)
		}
		if i == m.period {
			l = l.add("["+status.PeriodName(days)+"]", bold)
		} else {
			l = l.add(status.PeriodName(days), faint)
		}
	}
	return l
}

// header is the first line: the periods, when the values were read, and the
// time. It also tells if there is room for the second of them.
func (m *model) header(w int) (l line, told bool) {
	now := m.opts.now()
	clock := now.Format("15:04")
	read := ""
	switch {
	case m.refreshing:
		read = "refreshing…"
	case !m.refreshedAt.IsZero():
		read = "refreshed " + status.Age(m.refreshedAt, now)
	}

	type side struct {
		text line
		told bool
	}
	periods := func(after string) line {
		if after == "" {
			return m.periods()
		}
		return m.periods().space(5).add(after, faint)
	}
	sides := []side{{periods(clock), false}, {periods(""), false}, {textLine(clock, faint), false}}
	if read != "" {
		both := read + "   " + clock
		sides = []side{
			{periods(both), true}, {periods(read), true}, {periods(clock), false}, {periods(""), false},
			{textLine(both, faint), true}, {textLine(read, faint), true}, {textLine(clock, faint), false},
		}
	}
	l = line{}.space(1).add("burntop", heading)
	for _, s := range sides {
		// Apart from the name, and one column from the edge.
		if gap := w - l.width() - s.text.width() - 1; gap >= 2 {
			return l.space(gap).join(s.text), s.told
		}
	}
	return l, false
}

func framed(w, h int) bool { return w >= frameWidth && h >= frameHeight }

// list is the providers, with the details of the selected one beside them in a
// wide window, and the limits and the spend under them. Too low a window loses
// those first, then the empty lines, and then scrolls.
func (m *model) list(w, h int) []line {
	if len(m.providers) == 1 {
		if lines := m.single(w, h); lines != nil {
			return lines
		}
	}
	listed, inner, border := w, w, 0
	beside := false
	if framed(w, h) {
		border = 2
		beside = w >= besideFrom && len(m.providers) > 1
		if beside {
			listed = w * 3 / 5
		}
		inner = listed - 4
	}
	now := m.opts.now()

	var body []line
	var from, to int
	switch {
	case len(m.providers) > 0:
		body, from, to = m.entries(inner, true, now)
	case m.loaded:
		body = wrap(status.Empty, plain, inner)
	case m.loadErr == nil:
		body = []line{textLine("loading…", faint)}
	}

	// The list takes what is under it leaves.
	tall := h
	var under []line
	if border > 0 && w >= chartsFrom {
		wanted := len(body) + border
		if beside {
			// Higher for long details, whichever is selected: what is under
			// does not move with the selection.
			longest := 0
			for _, p := range m.providers {
				longest = max(longest, len(details(p, w-listed-4, maxBar, now)))
			}
			wanted = max(wanted, min(longest+border, h-m.comfort(w)))
		}
		if under = m.under(w, h-wanted); under != nil {
			tall = wanted
		}
	}

	if len(body)+border > tall && len(m.providers) > 0 {
		body, from, to = m.entries(inner, false, now)
	}
	offset, room := 0, max(tall-border, 0)
	if to > room {
		// The selected entry stays in sight, from its first line.
		offset = min(from, to-room)
	}
	total := len(body)
	body = body[offset:min(offset+room, total)]
	if border == 0 {
		return body
	}
	out := box(textLine("providers", bold), nil, fill(body, room), listed, listRole, offset > 0, offset+room < total)
	if beside {
		out = join(out, m.panel(w-listed, tall, now))
	}
	return append(out, under...)
}

// single is the only provider in a wide window: its details take the place of
// the list, which would repeat them. In a low window they lose the empty lines.
// It is nil if they do not fit, or if only the list leaves room for a chart.
func (m *model) single(w, h int) []line {
	if w < besideFrom {
		return nil
	}
	p, now := m.providers[0], m.opts.now()
	body := details(p, w-4, w, now)
	if missing := unknowns(p); missing != nil {
		if len(body) > 0 {
			body = append(body, nil)
		}
		body = append(body, missing...)
	}
	if len(body)+2 > h-m.comfort(w) {
		body = slices.DeleteFunc(body, func(l line) bool { return l == nil })
	}
	tall := len(body) + 2
	if tall > h {
		return nil
	}
	under := m.under(w, h-tall)
	if under == nil {
		listed, _, _ := m.entries(w-4, false, now)
		if m.under(w, h-len(listed)-2) != nil {
			return nil
		}
		tall = h
	}
	return append(box(textLine(p.Name, bold), nil, fill(body, tall-2), w, listRole, false, false), under...)
}

// comfort is how many lines the limits and the spend get before long details
// take more: beside the list they are cut, alone they lose the empty lines.
func (m *model) comfort(w int) int {
	limits, spend := len(m.limits(w)) > 0, m.chartTotal().found
	switch {
	case limits && spend:
		return limitsFrom
	case limits || spend:
		return comfortChart
	}
	return 0
}

// under is what goes below the list in h lines: the limits over time, and the
// spend with its models. A low window loses the limits before the spend.
func (m *model) under(w, h int) []line {
	t := m.chartTotal()
	limits := m.limits(w)
	high := 0 // of the limits
	switch {
	case len(limits) == 0:
	case !t.found:
		if h >= minLimitHeight {
			high = h
		}
	case h >= limitsFrom:
		high = h * 2 / 5
		if h >= 36 {
			high = h / 2
		}
		high = max(high, minLimitHeight)
	}

	var spend []line
	if t.found && h-high >= spendFrom {
		spend = m.spend(t, w, h-high)
	}
	if spend == nil && len(limits) > 0 && h >= minLimitHeight {
		high = h
	}
	if high == 0 {
		return spend
	}
	return append(m.limitBoxes(limits, w, high), spend...)
}

// spend is the chart of the spend, with the models beside it in a wide window.
func (m *model) spend(t total, w, h int) []line {
	if w >= modelsFrom {
		if p, currency, found := m.modelsOf(t.Currency); found {
			half := w / 2
			if chart := m.spendBox(t, half, h); chart != nil {
				return join(chart, m.modelsBox(p, currency, len(t.others) > 0, w-half, h))
			}
		}
	}
	return m.spendBox(t, w, h)
}

// panel is the details of the selected provider, in a box of h lines. What does
// not fit is in the full page.
func (m *model) panel(w, h int, now time.Time) []line {
	p := m.providers[m.cursor]
	body := details(p, w-4, maxBar, now)
	room := h - 2
	if len(body) > room {
		body = slices.DeleteFunc(body, func(l line) bool { return l == nil })
	}
	var note line
	more := len(body) > room
	if more {
		body, note = body[:room], textLine("⏎ for all", faint)
	}
	return box(textLine(p.Name, bold), note, fill(body, room), w, listRole, false, more)
}

// page is a box of text that scrolls, under a title.
func (m *model) page(title line, w, h int, content func(inner int) []line) []line {
	inner, border := w, 0
	if framed(w, h) {
		inner, border = w-4, 2
	}
	body := content(inner)
	room := max(h-border, 0)
	if border == 0 && h > 1 {
		room = h - 1 // under the title
	}
	if len(body) > room {
		body = slices.DeleteFunc(body, func(l line) bool { return l == nil })
	}
	total := len(body)
	m.scroll = min(m.scroll, max(total-room, 0))
	body = body[m.scroll:min(m.scroll+room, total)]
	if border == 0 {
		if h > 1 {
			return append([]line{title}, body...)
		}
		return body
	}
	return box(title, textLine("esc back", faint), fill(body, room), w, listRole, m.scroll > 0, m.scroll+room < total)
}

// footer has what there is to tell, then the keys that fit. A message that does
// not fit on one line takes up to most lines, without the keys. told is set if
// the first line tells of a refresh.
func (m *model) footer(w, most int, told bool) []line {
	var message string
	var s style
	switch {
	case m.note != "" && !due(m.opts.now(), m.noteUntil, noteFor):
		message, s = m.note, m.noteStyle
	case m.loadErr != nil:
		message, s = "! cannot read the saved state: "+m.loadErr.Error(), colored(badRole)
	case m.refreshErr != nil:
		message, s = "! refresh failed: "+m.refreshErr.Error(), colored(badRole)
	case m.refreshing && !told:
		message, s = "refreshing…", bold
	}
	l := line{}.space(1)
	gap := 0
	if message != "" {
		l, gap = l.add(message, s), 3
		if l.width() > w && most > 1 && w > 1 {
			lines := wrap(message, s, w-1)
			if len(lines) > most {
				lines = lines[:most]
				lines[most-1] = lines[most-1].add("…", s)
			}
			for i := range lines {
				lines[i] = line{}.space(1).join(lines[i]).fit(w)
			}
			return lines
		}
	}

	keys := []string{
		"↑↓ select   ⏎ details   tab period   t theme   b background   r refresh   ? help   q quit",
		"↑↓ select   ⏎ details   tab period   t theme   r refresh   ? help   q quit",
		"↑↓ select   ⏎ details   tab period   r refresh   ? help   q quit",
		"⏎ details   ? help   q quit", "? help   q quit", "q quit",
	}
	switch m.screen {
	case detailScreen:
		keys = []string{"↑↓ scroll   esc back   r refresh   ? help   q quit", "esc back   q quit", "q quit"}
	case helpScreen:
		keys = []string{"↑↓ scroll   esc back   q quit", "esc back   q quit", "q quit"}
	}
	for _, k := range keys {
		if l.width()+gap+width(k) <= w {
			return []line{l.space(gap).add(k, faint)}
		}
	}
	return []line{l.fit(w)}
}

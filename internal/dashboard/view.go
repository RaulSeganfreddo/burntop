package dashboard

// What goes where in the window. It never gets more lines than it has, nor a
// line wider than it is.

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	// A wider window leaves room on the right.
	maxWidth = 104
	// Below these there are no frames.
	frameWidth, frameHeight = 24, 3
	// How many lines a long message can take at the bottom.
	maxFooter = 3
)

// View implements tea.Model.
func (m *model) View() tea.View {
	var out []string
	for _, l := range m.lines() {
		out = append(out, l.render(!m.opts.NoColor))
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
	w, h := min(m.width, maxWidth), m.height
	var footer []line
	if h >= frameHeight {
		footer = m.footer(w, min(max(h/4, 1), maxFooter))
		h -= len(footer)
	}

	var lines []line
	switch {
	case m.screen == detailScreen && m.cursor < len(m.providers):
		p := m.providers[m.cursor]
		lines = m.page(textLine(p.Name, bold), w, h, func(inner int) []line { return details(p, inner, m.opts.now()) })
	case m.screen == helpScreen:
		lines = m.page(textLine("help", bold), w, h, help)
	default:
		lines = m.list(w, h)
	}
	for i := range lines {
		lines[i] = lines[i].fit(w)
	}
	if footer != nil {
		for len(lines) < h {
			lines = append(lines, nil)
		}
		lines = append(lines, footer...)
	}
	return lines
}

func framed(w, h int) bool { return w >= frameWidth && h >= frameHeight }

// list is the providers and, if there is room, the chart under them. Too low a
// window loses the chart first, then the empty lines, and then scrolls.
func (m *model) list(w, h int) []line {
	inner, border := w, 0
	if framed(w, h) {
		inner, border = w-4, 2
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

	var chart []line
	if border > 0 && m.width >= chartsFrom {
		// What is left after the list and the edges of both boxes.
		if spare := h - len(body) - 2*border - minChartRows; spare >= 0 {
			// Only odd heights.
			rows := minChartRows + min(spare, maxChartRows-minChartRows)&^1
			chart = m.chartBox(w, rows)
		}
	}

	if len(body)+border > h && len(m.providers) > 0 {
		body, from, to = m.entries(inner, false, now)
	}
	offset, room := 0, max(h-border, 0)
	if to > room {
		// The selected entry stays in sight, from its first line.
		offset = min(from, to-room)
	}
	total := len(body)
	body = body[offset:min(offset+room, total)]
	if border == 0 {
		return body
	}
	return append(box(textLine("providers", bold), nil, body, w, offset > 0, offset+room < total), chart...)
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
	return box(title, textLine("esc back", faint), body, w, m.scroll > 0, m.scroll+room < total)
}

// footer has what there is to tell, then the keys that fit. A message that does
// not fit on one line takes up to most lines, without the keys.
func (m *model) footer(w, most int) []line {
	var message string
	var s style
	switch {
	case m.note != "" && !due(m.opts.now(), m.noteUntil, noteFor):
		message, s = m.note, colored(yellow)
	case m.loadErr != nil:
		message, s = "! cannot read the saved state: "+m.loadErr.Error(), colored(red)
	case m.refreshErr != nil:
		message, s = "! refresh failed: "+m.refreshErr.Error(), colored(red)
	case m.refreshing:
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

	keys := []string{"↑↓ select   ⏎ details   tab period   r refresh   ? help   q quit", "⏎ details   ? help   q quit", "? help   q quit", "q quit"}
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

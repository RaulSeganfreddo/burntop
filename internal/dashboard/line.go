package dashboard

// The screen is made of lines of styled texts, so that every width is known
// and nothing wraps or overflows.

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// Only the sixteen colours of the terminal are used, so that the screen follows
// its theme, light or dark. Nothing is told by colour alone.
const (
	red    = 31
	green  = 32
	yellow = 33
	cyan   = 36
)

type style struct {
	color     int // as its SGR code, or zero for the colour of the terminal
	bold, dim bool
}

var (
	plain = style{}
	bold  = style{bold: true}
	faint = style{dim: true}
)

func colored(color int) style { return style{color: color} }

type span struct {
	text  string
	style style
}

type line []span

// textLine is a line of one text.
func textLine(text string, s style) line { return line{}.add(text, s) }

// add appends a text. Every text of the screen goes through here: none of them,
// wherever it comes from, can send control sequences to the terminal.
func (l line) add(text string, s style) line {
	return append(l, span{clean(text), s})
}

func (l line) join(other line) line { return append(l, other...) }

// space appends n spaces.
func (l line) space(n int) line {
	if n <= 0 {
		return l
	}
	return append(l, span{text: strings.Repeat(" ", n)})
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		// The selectors of emoji make some terminals disagree on the width.
		case !unicode.IsPrint(r) || unicode.Is(unicode.Variation_Selector, r):
			return -1
		}
		return r
	}, s)
}

func width(s string) int { return ansi.StringWidth(s) }

func (l line) width() int {
	n := 0
	for _, s := range l {
		n += width(s.text)
	}
	return n
}

// fit cuts the line to at most w columns, marking that something is missing.
func (l line) fit(w int) line {
	if l.width() <= w {
		return l
	}
	var out line
	left := w - 1 // one is for the mark
	for _, s := range l {
		if n := width(s.text); n <= left {
			out = append(out, s)
			left -= n
			continue
		}
		if w > 0 {
			out = append(out, span{ansi.Truncate(s.text, left, "") + "…", s.style})
		}
		break
	}
	return out
}

// pad makes the line exactly w columns wide.
func (l line) pad(w int) line {
	l = l.fit(w)
	return l.space(w - l.width())
}

// render gives the text to print. Without colors, bold and dim stay.
func (l line) render(colors bool) string {
	var out strings.Builder
	for _, s := range l {
		var codes []string
		if s.style.bold {
			codes = append(codes, "1")
		}
		if s.style.dim {
			codes = append(codes, "2")
		}
		if s.style.color != 0 && colors {
			codes = append(codes, strconv.Itoa(s.style.color))
		}
		if codes == nil {
			out.WriteString(s.text)
			continue
		}
		out.WriteString("\x1b[" + strings.Join(codes, ";") + "m" + s.text + "\x1b[m")
	}
	return out.String()
}

// wrap breaks a text into lines of at most w columns, between words.
func wrap(text string, s style, w int) []line {
	var lines []line
	for part := range strings.SplitSeq(ansi.Wrap(clean(text), max(w, 1), ""), "\n") {
		lines = append(lines, textLine(strings.TrimSpace(part), s))
	}
	return lines
}

// flow puts the fields on a line, and starts another one when the next does not
// fit.
func flow(fields []line, gap, w int) []line {
	var lines []line
	var current line
	for _, f := range fields {
		if current != nil && current.width()+gap+f.width() > w {
			lines = append(lines, current)
			current = nil
		}
		if current != nil {
			current = current.space(gap)
		}
		current = current.join(f)
	}
	if current != nil {
		lines = append(lines, current)
	}
	return lines
}

// padLeft aligns a text to the right of w columns.
func padLeft(s string, w int) string { return strings.Repeat(" ", max(w-width(s), 0)) + s }

func padRight(s string, w int) string { return s + strings.Repeat(" ", max(w-width(s), 0)) }

// cut shortens a text to at most w columns.
func cut(s string, w int) string { return ansi.Truncate(clean(s), w, "…") }

// box frames the body, with a title on the left of the top edge and a note on
// the right. above and below say that there are more lines there.
func box(title, note line, body []line, w int, above, below bool) []line {
	if above && note == nil {
		note = textLine("↑ more", faint)
	}
	// The edge around a title and a note, with one dash between them.
	const around = 9
	top := textLine("╭─ ", faint)
	if note != nil && title.width()+note.width()+around <= w {
		dashes := w - title.width() - note.width() - around + 1
		top = top.join(title).space(1).add(strings.Repeat("─", dashes), faint).space(1).join(note).space(1).add("─╮", faint)
	} else {
		title = title.fit(w - 5)
		top = top.join(title).space(1).add(strings.Repeat("─", w-title.width()-5), faint).add("╮", faint)
	}
	lines := []line{top}
	for _, l := range body {
		framed := textLine("│ ", faint).join(l.pad(w - 4))
		lines = append(lines, framed.space(1).add("│", faint))
	}
	bottom := textLine("╰", faint)
	if below {
		return append(lines, bottom.add(strings.Repeat("─", w-11), faint).add(" ↓ more ─╯", faint))
	}
	return append(lines, bottom.add(strings.Repeat("─", w-2)+"╯", faint))
}

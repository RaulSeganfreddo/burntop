package dashboard

// The screen is made of lines of styled texts, so that every width is known
// and nothing wraps or overflows.

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// How much of its colour a faded text keeps. With 256 colours it keeps more, or
// it would come out gray.
const fade, fadeIndexed = 0.45, 0.6

// The same for what is out of the way.
const away, awayIndexed = 0.25, 0.45

// style is how a text looks. Nothing is told by colour alone.
type style struct {
	role  role
	bold  bool
	faded bool // drawn towards the background, such as the body of a graph
	away  bool // even more so, such as the days outside the period
}

var (
	plain = style{}
	bold  = style{bold: true}
	faint = style{role: faintRole}
	// heading is the name and the mark of the selection.
	heading = style{role: listRole, bold: true}
	track   = style{role: trackRole}
)

func colored(r role) style { return style{role: r} }

// look is how the screen is painted.
type look struct {
	theme      *theme // nil has no colours, only bold and dim
	background bool
	indexed    bool // the terminal has 256 colours
}

// codes are the SGR codes of a style, or "" for none.
func (k look) codes(s style) string {
	var codes []string
	if s.bold {
		codes = append(codes, "1")
	}
	// Without colours of its own, what is not prominent is dim.
	dim := s.faded || s.away || s.role == faintRole || s.role == trackRole
	switch {
	case k.theme == nil:
		if dim {
			codes = append(codes, "2")
		}
	case k.theme.code != nil:
		code := k.theme.code[s.role]
		if dim && code != "2" {
			codes = append(codes, "2")
		}
		if code != "" {
			codes = append(codes, code)
		}
	default:
		color := k.theme.colors[s.role]
		if s.faded || s.away {
			part := fade
			switch {
			case s.away && k.indexed:
				part = awayIndexed
			case s.away:
				part = away
			case k.indexed:
				part = fadeIndexed
			}
			color = mix(color, k.theme.back, part)
		}
		codes = append(codes, k.colorCode("38", color))
		if k.background {
			codes = append(codes, k.colorCode("48", k.theme.back))
		}
	}
	return strings.Join(codes, ";")
}

// colorCode sets the foreground, with base 38, or the background, with 48.
func (k look) colorCode(base string, c rgb) string {
	if k.indexed {
		return base + ";5;" + strconv.Itoa(indexed(c))
	}
	return base + ";2;" + strconv.Itoa(int(c[0])) + ";" + strconv.Itoa(int(c[1])) + ";" + strconv.Itoa(int(c[2]))
}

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

// render gives the text to print. Without colors, bold and dim stay, and the
// empty part of a bar has another square: dim alone is not enough there.
func (l line) render(k look) string {
	var out strings.Builder
	current := ""
	set := func(codes string) {
		if codes == current {
			return
		}
		if current != "" {
			out.WriteString("\x1b[m")
		}
		if codes != "" {
			out.WriteString("\x1b[" + codes + "m")
		}
		current = codes
	}
	for _, s := range l {
		text := s.text
		if s.style.role == trackRole && k.theme == nil {
			text = strings.ReplaceAll(text, "■", "□")
		}
		if text != "" {
			set(k.codes(s.style))
			out.WriteString(text)
		}
	}
	set("")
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

// join puts two blocks of as many lines side by side.
func join(left, right []line) []line {
	for i := range left {
		left[i] = left[i].join(right[i])
	}
	return left
}

// fill makes the body of a box h lines high.
func fill(body []line, h int) []line {
	for len(body) < h {
		body = append(body, nil)
	}
	return body
}

// cut shortens a text to at most w columns.
func cut(s string, w int) string { return ansi.Truncate(clean(s), w, "…") }

// box frames the body in the colour of its zone, with a title on the left of
// the top edge and a note on the right. above and below say that there are more
// lines there.
func box(title, note line, body []line, w int, zone role, above, below bool) []line {
	if above && note == nil {
		note = textLine("↑ more", faint)
	}
	edge := colored(zone)
	// The edge around a title and a note, with one dash between them.
	const around = 9
	top := textLine("╭─┐", edge)
	if note != nil && title.width()+note.width()+around <= w {
		dashes := w - title.width() - note.width() - around + 1
		top = top.join(title).add("┌"+strings.Repeat("─", dashes)+"┐", edge).join(note).add("┌─╮", edge)
	} else {
		title = title.fit(w - 6)
		top = top.join(title).add("┌"+strings.Repeat("─", w-title.width()-6)+"─╮", edge)
	}
	lines := []line{top}
	for _, l := range body {
		framed := textLine("│ ", edge).join(l.pad(w - 4))
		lines = append(lines, framed.add(" │", edge))
	}
	if below {
		return append(lines, textLine("╰"+strings.Repeat("─", w-11), edge).add(" ↓ more ", faint).add("─╯", edge))
	}
	return append(lines, textLine("╰"+strings.Repeat("─", w-2)+"╯", edge))
}

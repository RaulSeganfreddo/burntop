package dashboard

// The models that the spend of one provider went to.

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	// Below this width there are no models beside the spend.
	modelsFrom = 120
	// The longest names of models and keys, and the shortest bar.
	maxModel, maxKey, minModelBar = 64, 12, 8
	// The name of a model is cut no shorter than this to keep a column.
	minModel = 12
	// Up to here a name goes before the bar, then it leaves it a third of the room.
	freeModel = 32
)

// hasModels tells whether the spend of a provider is known by model.
func hasModels(p status.Provider) bool { return len(p.Models[len(status.Periods)-1]) > 0 }

// modelsOf returns whose models are shown, if anybody's are known: the selected
// provider, or else the first. Also in which currency: that of the chart, if it
// spent in it.
func (m *model) modelsOf(currency string) (p status.Provider, in string, found bool) {
	i := m.cursor
	if i >= len(m.providers) || !hasModels(m.providers[i]) {
		i = slices.IndexFunc(m.providers, hasModels)
	}
	if i < 0 {
		return status.Provider{}, "", false
	}
	p = m.providers[i]
	all := p.Models[len(status.Periods)-1]
	if !slices.ContainsFunc(all, func(x status.Model) bool { return x.Currency == currency }) {
		currency = all[0].Currency
	}
	return p, currency, true
}

// modelRow is the texts of one line of the table.
type modelRow struct {
	name, key, requests, tokens, spent string
	value                              money.Micros
}

// modelsBox is the table of the models of a provider in the period, in a box of
// h lines.
func (m *model) modelsBox(p status.Provider, currency string, mixed bool, w, h int) []line {
	period := status.Periods[m.period]
	of := cut(p.Name, maxName) + ", "
	if mixed {
		of += currency + ", "
	}
	note := textLine(of+status.PeriodName(period), plain)
	inner, room := w-4, h-2

	var rows []modelRow
	var all money.Micros
	for _, x := range p.Models[m.period] {
		if x.Currency != currency {
			continue
		}
		tokens := status.Unknown
		if x.Tokens.Known {
			tokens = tokenCount(x.Tokens.Value)
			if x.Tokens.Partial {
				tokens += "+"
			}
		}
		rows = append(rows, modelRow{
			name: cut(x.Name, maxModel), key: cut(x.Key, maxKey), requests: thousands(x.Requests), tokens: tokens,
			spent: status.Spend{Currency: currency}.Text(x.Spent), value: x.Spent.Value,
		})
		all += x.Spent.Value
	}

	var body []line
	if len(rows) == 0 {
		// No rows is no spend only if everything was read.
		text := "no model was used"
		if i := slices.IndexFunc(p.Spend, func(s status.Spend) bool { return s.Currency == currency }); i < 0 ||
			!p.Spend[i].Total[m.period].Known || p.Spend[i].Total[m.period].Partial {
			text = "the models are not known"
		}
		body = wrap(text, faint, inner)
	} else {
		body = modelTable(rows, all, hue(m.ranks[p.ID]), inner, room)
	}
	return box(textLine("models", bold), note, fill(body[:min(len(body), room)], room), w, spendRole, false, false)
}

// modelTable lays out the models in w columns and at most h lines: a bar shows
// the part of each in the total.
func modelTable(rows []modelRow, total money.Micros, bars role, w, h int) []line {
	head := modelRow{name: "model", key: "key", requests: "requests", tokens: "tokens", spent: "spend"}
	var name, key, requests, tokens, spent int
	for _, r := range append([]modelRow{head}, rows...) {
		name, requests = max(name, width(r.name)), max(requests, width(r.requests))
		tokens, spent = max(tokens, width(r.tokens)), max(spent, width(r.spent))
	}
	for _, r := range rows {
		if r.key != "" {
			key = max(key, width(r.key), len(head.key))
		}
	}
	// What is left to the name. A narrow table loses columns for it.
	left := func() int {
		n := w - spent - 2
		for _, c := range []int{key, requests, tokens} {
			if c > 0 {
				n -= c + 2
			}
		}
		return n
	}
	for _, column := range []*int{&tokens, &requests, &key} {
		if left() < min(name, minModel) {
			*column = 0
		}
	}
	name = max(min(name, left(), max(freeModel, left()*2/3)), 0)
	// The rest is for the bar, or keeps the numbers on the right.
	free := left() - name

	row := func(r modelRow, bar line, s, amount style) line {
		l := textLine(padRight(cut(r.name, name), name), s)
		if key > 0 {
			l = l.space(2).add(padRight(r.key, key), faint)
		}
		if free > 0 {
			l = l.space(2).join(bar.pad(free - 2))
		}
		if requests > 0 {
			l = l.space(2).add(padLeft(r.requests, requests), s)
		}
		if tokens > 0 {
			l = l.space(2).add(padLeft(r.tokens, tokens), s)
		}
		return l.space(2).add(padLeft(r.spent, spent), amount)
	}

	lines := []line{row(head, nil, faint, faint)}
	// The last line says how many more there are.
	shown := len(rows)
	if shown > h-1 {
		shown = max(h-2, 0)
	}
	spaced := h-1 >= 2*len(rows)
	for _, r := range rows[:shown] {
		if spaced {
			lines = append(lines, nil)
		}
		var bar line
		if cells := free - 2; cells >= minModelBar {
			full := 0
			if r.value > 0 {
				// Any spend takes at least one square.
				full = min(max(int(math.Round(float64(r.value)/float64(total)*float64(cells))), 1), cells)
			}
			bar = textLine(strings.Repeat(square, full), colored(bars)).add(strings.Repeat(square, cells-full), track)
		}
		lines = append(lines, row(r, bar, plain, bold))
	}
	if more := len(rows) - shown; more > 0 {
		lines = append(lines, textLine("+"+strconv.Itoa(more)+" more", faint))
	}
	return lines
}

// tokenCount shortens a count of tokens.
func tokenCount(n int64) string {
	for _, unit := range []struct {
		from, size float64
		mark       string
	}{{999_950_000, 1e9, "B"}, {999_950, 1e6, "M"}, {1000, 1e3, "K"}} {
		if float64(n) >= unit.from {
			return strconv.FormatFloat(float64(n)/unit.size, 'f', 1, 64) + unit.mark
		}
	}
	return strconv.FormatInt(n, 10)
}

// thousands writes a number with commas.
func thousands(n int64) string {
	text := strconv.FormatInt(n, 10)
	for i := len(text) - 3; i > 0 && text[i-1] != '-'; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
}

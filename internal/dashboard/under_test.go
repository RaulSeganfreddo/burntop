package dashboard

// What is under the list, and the themes. All values are made up.

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/status"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// drawnText is the lines of a graph as they look in the theme of the terminal.
func drawnText(use []status.Use, w, rows int) (plainText, codes []string, empty bool) {
	d := graph(use, ago(24*time.Hour), testNow, w, rows)
	for _, l := range d.lines {
		plainText = append(plainText, l.text())
		codes = append(codes, l.render(sixteen))
	}
	return plainText, codes, d.empty
}

func use(from, to time.Duration, percent float64, held bool) status.Use {
	return status.Use{From: ago(from), To: ago(to), Percent: percent, Held: held}
}

func TestTheGraphOfALimit(t *testing.T) {
	// Six cells for 24 hours: two hours for each value.
	const day = 24 * time.Hour
	text, codes, empty := drawnText([]status.Use{
		use(day, 22*time.Hour, 100, false),
		use(22*time.Hour, 18*time.Hour, 100, true),
		// Nothing is known from 18 to 8 hours ago.
		use(8*time.Hour, 6*time.Hour, 50, false),
		use(6*time.Hour, 4*time.Hour, 0, false),
		use(2*time.Hour, 0, 25, false),
	}, 6, 2)
	if want := []string{"⣿⡇    ", "⣿⡇  ⣇⢠"}; !slices.Equal(text, want) || empty {
		t.Fatalf("graph %q, empty %v", text, empty)
	}
	// The top of what was read is bright, what is only held is faded: the colours
	// are those of the height.
	if want := []string{"\x1b[33m⣿\x1b[m\x1b[2;33m⡇    \x1b[m", "\x1b[2;32m⣿⡇  \x1b[m\x1b[32m⣇⢠\x1b[m"}; !slices.Equal(codes, want) {
		t.Errorf("colours %q", codes)
	}
	// From 70% of the height the colour warns.
	_, codes, _ = drawnText([]status.Use{use(day, 0, 100, false)}, 1, 10)
	for i, want := range []string{"\x1b[31m", "\x1b[2;33m", "\x1b[2;33m", "\x1b[2;32m"} {
		if !strings.HasPrefix(codes[i], want) {
			t.Errorf("line %d: %q, want %q", i, codes[i], want)
		}
	}
	// What is beyond the allowance stays on the scale.
	text, _, _ = drawnText([]status.Use{use(day, 0, 1234, false)}, 2, 2)
	if !slices.Equal(text, []string{"⣿⣿", "⣿⣿"}) {
		t.Errorf("over 100%%: %q", text)
	}
	// What was read long before does not reach the graph, and a read of this very
	// moment does.
	text, _, empty = drawnText([]status.Use{use(400*day, 399*day, 50, false)}, 3, 1)
	if !empty || text[0] != "   " {
		t.Errorf("old read: %q, empty %v", text, empty)
	}
	text, _, empty = drawnText([]status.Use{use(0, -15*time.Minute, 100, false)}, 3, 1)
	if empty || text[0] != "  ⢸" {
		t.Errorf("read now: %q, empty %v", text, empty)
	}
}

// boxes counts the boxes of limits.
func boxes(text string) int { return strings.Count(text, " ago") - strings.Count(text, "m ago") }

// In a window of any width.
func TestAVeryWideGraph(t *testing.T) {
	month := 30 * 24 * time.Hour
	d := graph([]status.Use{use(month, 0, 50, false)}, ago(month), testNow, 5000, 1)
	if text := d.lines[0].text(); d.empty || text != strings.Repeat("⣤", 5000) {
		t.Errorf("%d cells, empty %t", strings.Count(text, "⣤"), d.empty)
	}
}

func TestTheBoxesOfTheLimits(t *testing.T) {
	m := shown(120, 45, madeUp())
	text := screenText(t, m)
	contains(t, text, "╭─┐Claude Code 5h┌", "┐74%┌─╮╭─┐Claude Code 7d┌", "Mistral month", "NanoGPT week", "24h ago", "now")
	lacks(t, text, "no reads")
	press(m, "2")
	contains(t, screenText(t, m), "7 days ago")
	press(m, "3")
	contains(t, screenText(t, m), "30 days ago")

	// A quota of which nothing is known says so. A value that is held is known.
	providers := madeUp()
	providers[0].History = [][]status.Use{nil, {use(30*time.Hour, 0, 40, true)}}
	m = shown(120, 45, providers)
	if n := strings.Count(screenText(t, m), "no reads in 24h"); n != 1 {
		t.Errorf("%d boxes without reads", n)
	}
	press(m, "3")
	contains(t, screenText(t, m), "no reads in 30 days")

	// In a low window with too many lines about the spend, they take its place.
	providers = madeUp()
	since(&providers[1].Spend[0], 3)
	providers[2].Spend[0].ReadAt, providers[2].Spend[0].Daily = time.Time{}, [status.ChartDays]status.Amount{}
	m = shown(60, 40, providers)
	if m.spend(m.chartTotal(), 60, minLimitHeight) != nil {
		t.Fatal("the spend fits")
	}
	if n := len(m.under(60, minLimitHeight)); n != minLimitHeight {
		t.Errorf("%d lines", n)
	}

	// Not enough height under the list, or no quota: there are none.
	lacks(t, screenText(t, shown(120, 30, madeUp())), "24h ago")
	contains(t, screenText(t, shown(120, 30, madeUp())), "spend per day")
	none := screenText(t, shown(120, 45, madeUp()[2:3]))
	lacks(t, none, "24h ago")
	contains(t, none, "spend per day")
	// Without a spend they take what is left.
	only := screenText(t, shown(120, 45, madeUp()[:1]))
	contains(t, only, "24h ago")
	lacks(t, only, "spend per day", "models")
}

func TestManyLimits(t *testing.T) {
	providers := madeUp()
	for i := range 9 {
		providers = append(providers, status.Provider{ID: fmt.Sprint(i), Name: fmt.Sprintf("Other %d", i), View: store.View{
			Quotas: []store.Quota{quota("day", used(float64(i)), time.Hour, 0)}, Reads: reads("quota"),
		}})
	}
	for _, w := range []int{60, 80, 120, 200} {
		m := shown(w, 80, providers)
		for range m.providers {
			text := screenText(t, m)
			var wide []string
			for _, p := range m.providers[m.cursor : m.cursor+1] {
				for _, q := range p.Quotas {
					wide = append(wide, q.Window)
				}
			}
			chosen := m.limits(w)
			if len(chosen) != w/minLimitWidth {
				t.Errorf("%d columns: %d boxes", w, len(chosen))
			}
			has := 0
			for _, l := range chosen {
				if l.provider == m.cursor {
					has++
				}
			}
			if has != len(wide) {
				t.Errorf("%d columns: %d boxes of the selected %s, want %d\n%s", w, has, m.selected, len(wide), text)
			}
			// In the order of the list.
			if !slices.IsSortedFunc(chosen, func(a, b limit) int { return a.provider*100 + a.quota - b.provider*100 - b.quota }) {
				t.Errorf("boxes out of order: %v", chosen)
			}
			press(m, "j")
		}
	}
}

func TestTheModels(t *testing.T) {
	m := shown(150, 45, madeUp())
	// The first that has them, if the selected one does not.
	contains(t, screenText(t, m), "╭─┐models┌", "┐NanoGPT, today┌─╮", "requests", "tokens", "made-up-large  work", "93.0K", "$0.3100",
		"made-up-small  home", "320", "1.4M", "$0.1100")
	press(m, "3")
	contains(t, screenText(t, m), "NanoGPT, 30 days", "7,000", "31.0M", "$6.20")
	// Beside the spend only from 120 columns.
	lacks(t, screenText(t, shown(modelsFrom-1, 45, madeUp())), "models")
	contains(t, screenText(t, shown(modelsFrom, 45, madeUp())), "models")

	// Those of the selected provider, if it has them.
	providers := madeUp()
	providers[2].Models[0] = []status.Model{madeModel("made-up-other", "", 80_000, 3, 0)}
	providers[2].Models[2] = providers[2].Models[0]
	providers[2].Models[0][0].Tokens = status.Count{}
	providers[2].Spend[0].Estimated = false
	m = shown(150, 45, providers)
	press(m, "j", "j", "j")
	text := screenText(t, m)
	contains(t, text, "DeepSeek, today", "made-up-other", "unknown")
	// No column for keys without a label.
	lacks(t, text, "  key  ")

	// Counts that are only partly known are marked, as is spend.
	providers = madeUp()
	providers[1].Models[0][0].Tokens.Partial = true
	providers[1].Models[0][0].Spent.Partial = true
	contains(t, screenText(t, shown(150, 45, providers)), "93.0K+", "$0.3100+")

	// Too many for the box: the last line says how many more there are.
	providers = madeUp()
	for i := range 40 {
		providers[1].Models[0] = append(providers[1].Models[0], madeModel(fmt.Sprintf("made-up-%02d", i), "work", 1, 1, 1))
	}
	providers[1].Models[2] = providers[1].Models[0]
	text = screenText(t, shown(150, 30, providers))
	contains(t, text, "models", " more ")
	found := regexp.MustCompile(`\+(\d+) more`).FindStringSubmatch(text)
	shownRows := strings.Count(text, "made-up-")
	if found == nil || found[1] != fmt.Sprint(42-shownRows) {
		t.Errorf("%d rows shown, %v", shownRows, found)
	}

	// Nothing used in the period, or nothing known of it.
	providers = madeUp()
	providers[1].Models[0] = nil
	contains(t, screenText(t, shown(150, 45, providers)), "no model was used")
	providers[1].Spend[0].Total[0] = status.Amount{}
	contains(t, screenText(t, shown(150, 45, providers)), "the models are not known")

	// Nobody has any: the spend takes the whole width.
	providers = madeUp()
	providers[1].Models = [3][]status.Model{}
	text = screenText(t, shown(150, 45, providers))
	lacks(t, text, "models")
	for l := range strings.SplitSeq(text, "\n") {
		if strings.Contains(l, "spend per day") && strings.Count(l, "╭") != 1 {
			t.Errorf("line %q", l)
		}
	}
}

func TestModelsOfSeveralCurrencies(t *testing.T) {
	providers := madeUp()
	euro := madeModel("made-up-euro", "work", 2_000_000, 1, 1)
	euro.Currency = "EUR"
	providers[1].Models[0] = append(providers[1].Models[0], euro)
	providers[1].Models[2] = providers[1].Models[0]
	providers[1].Spend = append(providers[1].Spend, spending("EUR", false, [3]money.Micros{2_000_000, 2_000_000, 2_000_000}, 2_000_000))
	m := shown(150, 45, providers)
	// The chart is in the first currency, and the models with it.
	text := screenText(t, m)
	contains(t, text, "spend per day (UTC), EUR (also USD)", "NanoGPT, EUR, today", "made-up-euro", "€2.00")
	lacks(t, text, "made-up-large")
}

func TestTheColoursOfTheProviders(t *testing.T) {
	var providers []status.Provider
	for i, name := range []string{"One", "Two", "Three", "Four", "Five"} {
		providers = append(providers, status.Provider{ID: name, Name: name, View: store.View{
			Balances: []store.Balance{balance("USD", 1)}, Reads: reads("balance"),
		}, Spend: []status.Spend{spending("USD", false, [3]money.Micros{5, 5, 5}, money.Micros(1_000_000+i))}})
	}
	// The colour stays when the list changes: Five moves to the top of it.
	providers[4].Subscription = subscription(provider.SubActive, "")
	providers[4].Quotas = []store.Quota{quota("5h", used(1), time.Hour, 0)}
	providers[4].Balances = nil
	providers[4].Spend = nil
	providers[3].Subscription = subscription(provider.SubActive, "")
	m := shown(120, 40, providers)
	if m.providers[0].ID != "Four" && m.providers[0].ID != "Five" {
		t.Fatalf("order %q", m.providers[0].ID)
	}
	want := map[string]role{"One": spendRole, "Two": spend2Role, "Three": spend3Role, "Four": textRole}
	for name, r := range want {
		if got := hue(m.ranks[name]); got != r {
			t.Errorf("%s: role %d, want %d", name, got, r)
		}
	}
	var names []string
	for _, l := range m.chartTotal().legend() {
		names = append(names, strings.TrimPrefix(l.text(), "■ "))
	}
	if !slices.Equal(names, []string{"One", "Two", "Three", "Four"}) {
		t.Errorf("legend %v", names)
	}
}

func TestTheOwnersOfAColumn(t *testing.T) {
	for _, c := range []struct {
		values []money.Micros
		cells  int
		want   []int
	}{
		{[]money.Micros{3, 1}, 4, []int{0, 0, 0, 1}},
		// Any spend has a cell.
		{[]money.Micros{1_000_000, 1}, 4, []int{0, 0, 0, 1}},
		{[]money.Micros{1, 1_000_000}, 4, []int{0, 1, 1, 1}},
		{[]money.Micros{1, 0, 1_000_000, 1}, 3, []int{0, 2, 3}},
		// With fewer cells than spends, the largest.
		{[]money.Micros{5, 1, 9}, 2, []int{0, 2}},
		{[]money.Micros{5, 1, 9}, 1, []int{2}},
		{[]money.Micros{0, 7}, 2, []int{1, 1}},
	} {
		if got := owners(c.values, c.cells); !slices.Equal(got, c.want) {
			t.Errorf("owners(%v, %d) = %v, want %v", c.values, c.cells, got, c.want)
		}
	}
}

func TestCountsAreShort(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1.0K", 999_949: "999.9K", 999_950: "1.0M", 18_600_000: "18.6M", 1_234_000_000: "1.2B"} {
		if got := tokenCount(n); got != want {
			t.Errorf("tokenCount(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := thousands(n); got != want {
			t.Errorf("thousands(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestEveryTheme(t *testing.T) {
	var names []string
	for _, th := range themes {
		names = append(names, th.name)
	}
	// Those that the configuration accepts.
	if !slices.Equal(names, config.Themes) {
		t.Fatalf("themes %v, the configuration has %v", names, config.Themes)
	}
	for i, th := range themes {
		m := shown(150, 45, madeUp())
		m.theme = i
		for _, keys := range [][]string{{}, {"enter"}, {"?"}} {
			press(m, keys...)
			screenText(t, m)
			press(m, "esc")
		}
		if th.code != nil {
			continue
		}
		if got := contrast(th.colors[faintRole], th.back); got < faintContrast {
			t.Errorf("%s: faint text has a contrast of %.2f", th.name, got)
		}
		if got := contrast(th.colors[textRole], th.back); got < faintContrast {
			t.Errorf("%s: text has a contrast of %.2f", th.name, got)
		}
		// With 256 colours too, what is there can be told from the background.
		back := indexed(th.back)
		for r := range roles {
			for _, c := range []rgb{th.colors[r], mix(th.colors[r], th.back, fadeIndexed), mix(th.colors[r], th.back, awayIndexed)} {
				if indexed(c) == back {
					t.Errorf("%s: role %d disappears with 256 colours", th.name, r)
				}
			}
		}
		// The whole window has the background.
		content := m.View().Content
		background := look{}.colorCode("48", th.back)
		lines := strings.Split(content, "\n")
		if len(lines) != 45 {
			t.Errorf("%s: %d lines", th.name, len(lines))
		}
		for _, l := range lines {
			if ansi.StringWidth(l) != 150 {
				t.Errorf("%s: short line %q", th.name, ansi.Strip(l))
			}
			for _, span := range regexp.MustCompile("\x1b\\[([0-9;]+)m").FindAllStringSubmatch(l, -1) {
				if !strings.HasSuffix(span[1], background) {
					t.Fatalf("%s: a span without the background: %q", th.name, span[1])
				}
			}
			// Nothing is outside a span.
			if rest := regexp.MustCompile("\x1b\\[[0-9;]+m[^\x1b]*\x1b\\[m").ReplaceAllString(l, ""); rest != "" {
				t.Fatalf("%s: unpainted %q", th.name, rest)
			}
		}
	}
}

func TestTheIndexedColours(t *testing.T) {
	for c, want := range map[rgb]int{{0, 0, 0}: 16, {255, 255, 255}: 231, {42, 46, 56}: 236, {95, 135, 175}: 67, {128, 128, 128}: 244} {
		if got := indexed(c); got != want {
			t.Errorf("indexed(%v) = %d, want %d", c, got, want)
		}
	}
}

func TestKeysOfTheLooks(t *testing.T) {
	m := shown(120, 30, madeUp())
	painted := func() bool { return strings.Contains(m.View().Content, ";48;2;") }
	if m.theme != 0 || !painted() {
		t.Fatalf("theme %d, background %v", m.theme, painted())
	}
	press(m, "t")
	contains(t, screenText(t, m), `theme catppuccin: to keep it, set theme = "catppuccin" under [dashboard]`)
	press(m, "T", "T")
	contains(t, screenText(t, m), `set theme = "terminal" under [dashboard]`)
	if painted() {
		t.Error("the theme of the terminal has a background")
	}
	press(m, "b")
	contains(t, screenText(t, m), "this theme has the background of the terminal")
	press(m, "t", "b")
	contains(t, screenText(t, m), "background off: to keep it, set background = false under [dashboard]")
	if painted() || !strings.Contains(m.View().Content, ";38;2;") && !strings.Contains(m.View().Content, "[38;2;") {
		t.Error("the background is still there, or the colours are gone")
	}
	press(m, "b")
	contains(t, screenText(t, m), "background on: to keep it, set background = true under [dashboard]")
	if !painted() {
		t.Error("no background")
	}

	// As the configuration says.
	m = newModel(t.Context(), Options{Theme: "nord", NoBackground: true}, m.jobs)
	if themes[m.theme].name != "nord" || m.background {
		t.Errorf("theme %d, background %v", m.theme, m.background)
	}
	if m = newModel(t.Context(), Options{}, m.jobs); themes[m.theme].name != "ayu" || !m.background {
		t.Errorf("theme %d, background %v", m.theme, m.background)
	}
}

// What the terminal can show decides the colours.
func TestTheColoursOfTheTerminal(t *testing.T) {
	m := shown(120, 45, madeUp())
	m.theme = themeIndex("dracula")
	sgr := regexp.MustCompile("\x1b\\[([0-9;]+)m")
	codes := func() string {
		var all []string
		for _, found := range sgr.FindAllStringSubmatch(m.View().Content, -1) {
			all = append(all, found[1])
		}
		return " " + strings.Join(all, " ") + " "
	}
	for _, c := range []struct {
		profile       colorprofile.Profile
		rgb, indexed  bool
		colours, keys bool
	}{
		{colorprofile.TrueColor, true, false, true, true},
		{colorprofile.ANSI256, false, true, true, true},
		{colorprofile.ANSI, false, false, true, false},
		{colorprofile.ASCII, false, false, false, false},
		{colorprofile.NoTTY, false, false, false, false},
	} {
		m.Update(tea.ColorProfileMsg{Profile: c.profile})
		got := codes()
		if strings.Contains(got, "38;2;") != c.rgb || strings.Contains(got, "38;5;") != c.indexed ||
			regexp.MustCompile(`[ ;]3[1-6][ ;]`).MatchString(" "+got) != (c.colours && !c.rgb && !c.indexed) {
			t.Errorf("%v: codes %.200q", c.profile, got)
		}
		// A legend is only for colours.
		if text := screenText(t, m); strings.Contains(text, "■ NanoGPT") != c.colours {
			t.Errorf("%v: legend\n%s", c.profile, text)
		}
		before := m.theme
		press(m, "t")
		if (m.theme != before) != c.keys {
			t.Errorf("%v: theme %d after %d", c.profile, m.theme, before)
		}
		m.theme, m.note = before, ""
	}
}

func TestNoColorHasNoColours(t *testing.T) {
	m := shown(150, 45, madeUp())
	m.opts.NoColor = true
	for _, key := range []string{"1", "2", "3", "t", "b"} {
		press(m, key)
		for _, found := range regexp.MustCompile("\x1b\\[([0-9;]+)m").FindAllStringSubmatch(m.View().Content, -1) {
			if found[1] != "1" && found[1] != "2" && found[1] != "1;2" {
				t.Fatalf("after %s: code %q", key, found[1])
			}
		}
	}
	press(m, "1")
	text := screenText(t, m)
	contains(t, text, "there are no colours here", "74%", "93.0K")
	lacks(t, text, "■ NanoGPT", "■ DeepSeek")
}

// Three providers and several currencies, and nothing at all, at every kind of
// size.
func TestOddStatesFit(t *testing.T) {
	many := madeUp()
	for _, currency := range []string{"EUR", "CNY", "CHF"} {
		many = append(many, status.Provider{ID: currency, Name: currency, View: store.View{
			Balances: []store.Balance{balance(currency, 1_000_000)}, Reads: reads("balance"),
		}, Spend: []status.Spend{spending(currency, true, [3]money.Micros{1, 2, 3}, 1)}})
	}
	nothing := []status.Provider{{ID: "a", Name: "A", Hint: "made-up hint"}}
	for _, providers := range [][]status.Provider{many, nothing, nil} {
		for _, size := range append(sizes, [2]int{254, 68}, [2]int{150, 45}, [2]int{90, 30}, [2]int{50, 15}) {
			m := shown(size[0], size[1], providers)
			for range len(providers) + 1 {
				for _, key := range []string{"1", "3"} {
					press(m, key)
					screenText(t, m)
				}
				press(m, "j")
			}
		}
	}
}

// A long name is whole if there is room for it, and the bar stays.
func TestALongNameOfAModel(t *testing.T) {
	providers := madeUp()
	const name = "Made Up 5.3 Large Storytelling Preview For Tests"
	providers[1].Models[0] = []status.Model{madeModel(name, "work", 1, 1, 1)}
	contains(t, screenText(t, shown(240, 50, providers)), name+"  work  ■■■■■■■■")
	contains(t, screenText(t, shown(130, 50, providers)), "Made Up 5.3 Large", "…  work")
}

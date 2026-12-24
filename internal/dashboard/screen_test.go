package dashboard

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/RaulSeganfreddo/burntop/internal/money"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/status"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

var testNow = time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return testNow.Add(-d) }

func used(v float64) *float64 { return &v }

func quota(window string, percent *float64, resets, age time.Duration) store.Quota {
	q := store.Quota{Quota: provider.Quota{Window: window, UsedPercent: percent}, ObservedAt: ago(age)}
	if resets != 0 {
		q.ResetsAt = testNow.Add(resets)
	}
	return q
}

func subscription(state provider.SubState, plan string) *store.Subscription {
	return &store.Subscription{Subscription: provider.Subscription{State: state, Plan: plan}, ObservedAt: ago(2 * time.Minute)}
}

func balance(currency string, total money.Micros) store.Balance {
	return store.Balance{Balance: provider.Balance{Currency: currency, Total: total}, ObservedAt: ago(2 * time.Minute)}
}

func known(v money.Micros) status.Amount { return status.Amount{Value: v, Known: true} }

// spending has these amounts for the three periods and, in the last days, these
// amounts, with nothing spent before them.
func spending(currency string, estimated bool, periods [3]money.Micros, last ...money.Micros) status.Spend {
	s := status.Spend{Currency: currency, Estimated: estimated, ReadAt: ago(2 * time.Minute)}
	for i, v := range periods {
		s.Total[i] = known(v)
	}
	for i := range s.Daily {
		s.Daily[i] = known(0)
	}
	for i, v := range last {
		s.Daily[status.ChartDays-len(last)+i] = known(v)
	}
	return s
}

func reads(sources ...string) []store.ReadStatus {
	var all []store.ReadStatus
	for _, s := range sources {
		all = append(all, store.ReadStatus{Source: s, TriedAt: ago(2 * time.Minute), OKAt: ago(2 * time.Minute)})
	}
	return all
}

// through is a quota used more and more over the time before testNow.
func through(from, to float64, since time.Duration) []status.Use {
	var all []status.Use
	for at := since; at > 0; at -= time.Hour {
		percent := from + (to-from)*float64(since-at)/float64(since)
		all = append(all, status.Use{From: ago(at), To: ago(at - 15*time.Minute), Percent: percent},
			status.Use{From: ago(at - 15*time.Minute), To: ago(at - time.Hour), Percent: percent, Held: true})
	}
	return all
}

// madeModel is what one key spent on one model, with made-up counts.
func madeModel(name, key string, spent money.Micros, requests, tokens int64) status.Model {
	return status.Model{Name: name, Key: key, Currency: "USD", Spent: known(spent),
		Requests: requests, Tokens: status.Count{Value: tokens, Known: true}}
}

// The providers of the screen that was agreed, with made-up values.
func madeUp() []status.Provider {
	nano := spending("USD", false, [3]money.Micros{420_000, 2_650_000, 8_250_000}, 50_000, 60_000, 90_000, 300_000, 500_000, 120_000, 420_000)
	nano.Keys = []status.KeySpend{
		{Label: "work", ReadAt: ago(2 * time.Minute), Amounts: status.Amounts{known(310_000), known(1_900_000), known(6_200_000)}},
		{Label: "home", ReadAt: ago(2 * time.Minute), Amounts: status.Amounts{known(110_000), known(750_000), known(2_050_000)}},
	}
	return []status.Provider{
		{ID: "claude", Name: "Claude Code", Plan: "Pro", View: store.View{
			Subscription: subscription(provider.SubActive, ""),
			Quotas: []store.Quota{
				quota("5h", used(74), 80*time.Minute, 0),
				quota("7d", used(38), 76*time.Hour, 0),
			},
			Reads: reads(provider.SourceLimit5h, provider.SourceLimit7d),
		}, History: [][]status.Use{through(10, 74, 4*time.Hour), through(5, 38, 80*time.Hour)}},
		{ID: "nanogpt", Name: "NanoGPT", View: store.View{
			Subscription: subscription(provider.SubActive, ""),
			Quotas:       []store.Quota{quota("week", used(41), 72*time.Hour, 2*time.Minute)},
			Balances:     []store.Balance{balance("USD", 7_100_000)},
			Reads:        reads(provider.SourceBalance, provider.SourceQuota, provider.SourceSpend),
		}, Spend: []status.Spend{nano}, History: [][]status.Use{through(0, 41, 96*time.Hour)}, Models: [3][]status.Model{
			{madeModel("made-up-large", "work", 310_000, 12, 93_000), madeModel("made-up-small", "home", 110_000, 320, 1_400_000)},
			{madeModel("made-up-large", "work", 1_900_000, 80, 600_000), madeModel("made-up-small", "home", 750_000, 2100, 9_000_000)},
			{madeModel("made-up-large", "work", 6_200_000, 260, 2_000_000), madeModel("made-up-small", "home", 2_050_000, 7000, 31_000_000)},
		}},
		{ID: "deepseek", Name: "DeepSeek", View: store.View{
			Balances: []store.Balance{balance("USD", 3_550_000)},
			Reads:    reads(provider.SourceBalance),
		}, Spend: []status.Spend{spending("USD", true, [3]money.Micros{80_000, 500_000, 1_100_000}, 10_000, 10_000, 90_000, 30_000, 10_000, 70_000, 80_000)}},
		{ID: "mistral", Name: "Mistral", View: store.View{
			Subscription: subscription(provider.SubActive, "EDU"),
			Quotas:       []store.Quota{quota("month", used(12), 216*time.Hour, 2*time.Minute)},
			Reads:        reads(provider.SourceSubscription, provider.SourceQuota),
		}, History: [][]status.Use{through(2, 12, 40*24*time.Hour)}},
	}
}

// clock is the time of a test.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// shown is a model with these providers in a window of that size.
func shown(w, h int, providers []status.Provider) *model {
	m := newModel(context.Background(), Options{now: func() time.Time { return testNow }}, &sync.WaitGroup{})
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m.Update(loadedMsg{providers: providers})
	return m
}

func press(m *model, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		cmd = m.key(k)
	}
	return cmd
}

// screenText is the screen as plain text. It fails if it does not fit.
func screenText(t *testing.T, m *model) string {
	t.Helper()
	content := m.View().Content
	if content == "" {
		return ""
	}
	lines := strings.Split(ansi.Strip(content), "\n")
	if len(lines) > m.height {
		t.Errorf("%dx%d: %d lines", m.width, m.height, len(lines))
	}
	for _, l := range lines {
		// Both ways of measuring that terminals use.
		if ansi.StringWidth(l) > m.width || ansi.StringWidthWc(l) > m.width {
			t.Errorf("%dx%d: line too wide: %q", m.width, m.height, l)
		}
	}
	return strings.Join(lines, "\n")
}

func contains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
}

func lacks(t *testing.T, text string, unwanted ...string) {
	t.Helper()
	for _, u := range unwanted {
		if strings.Contains(text, u) {
			t.Errorf("%q in\n%s", u, text)
		}
	}
}

// sizes are windows from very wide to a single cell.
var sizes = [][2]int{{300, 80}, {120, 40}, {104, 24}, {80, 24}, {66, 24}, {60, 24}, {59, 20}, {50, 15}, {40, 12}, {30, 10}, {24, 6}, {23, 5}, {10, 3}, {10, 2}, {3, 1}, {1, 1}}

// Every screen of every state fits every window.
func TestEverythingFitsEveryWindow(t *testing.T) {
	long := strings.Repeat("長い名前🙂e\u0301 ", 20)
	odd := status.Provider{ID: "odd", Name: long, Plan: long, Hint: long, View: store.View{
		Subscription: subscription(provider.SubActive, long),
		Quotas:       []store.Quota{quota(long, used(1234567), 100*24*time.Hour, 500*24*time.Hour), quota("5h", nil, -time.Hour, time.Minute)},
		Balances:     []store.Balance{balance("CNY", -123_456_789_000_000), balance("USD", 1)},
		Reads: []store.ReadStatus{
			{Source: "spend", Label: long, TriedAt: testNow, Problem: long},
			{Source: "balance", TriedAt: testNow, Problem: "access denied"},
		},
	}, Spend: []status.Spend{spending("CNY", true, [3]money.Micros{1, 123_456_789_000_000, 9}, 1, 2, 3)}}
	odd.Spend[0].Keys = []status.KeySpend{{Label: long, ReadAt: ago(time.Hour), Amounts: status.Amounts{known(1), known(2), {}}}, {ReadAt: testNow}}
	odd.Spend[0].Total[1].Since = ago(48 * time.Hour)
	odd.Spend[0].Total[0].Partial = true
	odd.History = [][]status.Use{through(0, 1234567, 800*time.Hour)}
	for i := range odd.Models {
		odd.Models[i] = []status.Model{madeModel(long, long, 123_456_789_000_000, 9_000_000_000_000, 9_000_000_000_000_000), {Name: long, Currency: "CNY"}}
	}
	empty := status.Provider{ID: "empty", Name: "Empty", Hint: "run burntop collect"}

	many := append(madeUp(), odd, empty)
	for _, providers := range [][]status.Provider{nil, {empty}, {odd}, madeUp(), many} {
		for _, size := range sizes {
			m := shown(size[0], size[1], providers)
			m.loadErr = errors.New("made-up\nerror " + long)
			for range len(providers) + 1 {
				for _, keys := range [][]string{{}, {"enter"}, {"?"}} {
					press(m, keys...)
					screenText(t, m)
					for range 60 {
						press(m, "down")
					}
					screenText(t, m)
					press(m, "esc")
				}
				press(m, "down")
			}
		}
	}
}

func TestOrderAndSelection(t *testing.T) {
	providers := append([]status.Provider{{ID: "empty", Name: "Empty", Hint: "made-up hint"}}, madeUp()...)
	m := shown(100, 40, providers)
	names := func() string {
		var all []string
		for _, p := range m.providers {
			all = append(all, p.ID)
		}
		return strings.Join(all, " ")
	}
	// Subscription only, both, pay as you go only, no data; inside a group, the
	// order they came in.
	if got, want := names(), "claude mistral nanogpt deepseek empty"; got != want {
		t.Errorf("order %q, want %q", got, want)
	}
	press(m, "j", "j")
	if m.selected != "nanogpt" {
		t.Fatalf("selected %q", m.selected)
	}
	// The subscription of NanoGPT ends: it moves, and stays selected.
	changed := madeUp()
	changed[1].Subscription, changed[1].Quotas = subscription(provider.SubInactive, ""), nil
	m.Update(loadedMsg{providers: changed})
	if got, want := names(), "claude mistral nanogpt deepseek"; got != want || m.selected != "nanogpt" || m.cursor != 2 {
		t.Errorf("order %q, selected %q at %d", got, m.selected, m.cursor)
	}
	changed[0].Subscription, changed[0].Quotas, changed[0].Balances = nil, nil, []store.Balance{balance("USD", 1)}
	m.Update(loadedMsg{providers: changed})
	if got := names(); got != "mistral claude nanogpt deepseek" || m.selected != "nanogpt" || m.cursor != 2 {
		t.Errorf("order %q, selected %q at %d", got, m.selected, m.cursor)
	}
	// It is gone: the selection stays where it was.
	m.Update(loadedMsg{providers: []status.Provider{changed[0], changed[2]}})
	if m.selected != "deepseek" || m.cursor != 1 {
		t.Errorf("selected %q at %d", m.selected, m.cursor)
	}
	press(m, "up", "up", "up", "k")
	if m.cursor != 0 {
		t.Errorf("above the first: %d", m.cursor)
	}
}

func TestTheAgreedScreen(t *testing.T) {
	text := screenText(t, shown(80, 24, madeUp()))
	contains(t, text,
		"▌ Claude Code Pro", "Mistral     EDU", "NanoGPT     Sub+PAYG", "DeepSeek    PAYG",
		"74%  1h 20m  now", "38%  3d 4h", "12%  9d", "$0.4200 today     $7.10 left", "~$0.0800 today     $3.55 left",
		"╭─┐spend per day (UTC)┌", "■ NanoGPT  ■ DeepSeek   ~$0.5000 today┌─╮", "[today]  7 days  30 days",
		"↑↓ select   ⏎ details   tab period   t theme   r refresh   ? help   q quit", "■", "▁▁▂▅█▂▇", "⣿")
}

func TestKindsOfProvidersAndMissingData(t *testing.T) {
	one := func(p status.Provider) string {
		p.ID, p.Name = "one", "One"
		return screenText(t, shown(100, 30, []status.Provider{p}))
	}
	read := reads("balance")

	text := one(status.Provider{Hint: "run burntop setup claude, then use Claude Code"})
	contains(t, text, "no data yet: run burntop setup claude, then use Claude Code")

	// Never a bar nor a number for what is not known.
	text = one(status.Provider{View: store.View{Quotas: []store.Quota{quota("5h", nil, 0, time.Minute)}, Reads: read}})
	contains(t, text, "unknown  no reset time")
	lacks(t, text, "0%", "■", "··")

	text = one(status.Provider{View: store.View{Subscription: subscription(provider.SubActive, "Plus"), Reads: read}})
	contains(t, text, "Plus", "quota", "unknown")
	lacks(t, text, "0%", "■")

	text = one(status.Provider{View: store.View{Subscription: subscription(provider.SubInactive, "FREE"), Reads: read}})
	contains(t, text, "FREE", "no subscription")

	// Only failed reads.
	failed := []store.ReadStatus{{Source: "balance", TriedAt: testNow, Problem: "access denied"}, {Source: "spend", Label: "work", TriedAt: testNow, Problem: "timed out"}}
	text = one(status.Provider{View: store.View{Reads: failed}})
	contains(t, text, "unknown", "! balance: access denied (+1 more)")
	lacks(t, text, "0%", "$")
	m := shown(100, 30, []status.Provider{{ID: "one", Name: "One", View: store.View{Reads: failed}}})
	press(m, "enter")
	contains(t, screenText(t, m), "! balance: access denied (never read)", `! spend, key "work": timed out (never read)`)

	// A balance whose spend was never read, and the other way round.
	spend := status.Spend{Currency: "USD"}
	text = one(status.Provider{View: store.View{Balances: []store.Balance{balance("USD", 2_000_000)}, Reads: read}, Spend: []status.Spend{spend}})
	contains(t, text, "unknown today", "$2.00 left", "PAYG", "unknown today┌─╮", "One is not counted: what it cost is not known")
	// Nothing is known of any day.
	lacks(t, aboveTheKeys(text), "$0.00 today", "?", "·")
	text = one(status.Provider{View: store.View{Reads: read}, Spend: []status.Spend{spending("USD", false, [3]money.Micros{}, 0)}})
	contains(t, text, "$0.00 today", "balance unknown", "·······")

	// Above the whole allowance: the bar is full, the number is true.
	m = shown(100, 30, []status.Provider{{ID: "one", Name: "One", View: store.View{Quotas: []store.Quota{quota("5h", used(150), time.Hour, 0)}, Reads: read}}})
	m.opts.NoColor = true
	text = screenText(t, m)
	contains(t, text, "150%", "■■■■■■■■■■")
	lacks(t, text, "□")

	contains(t, screenText(t, shown(80, 24, nil)), "Nothing to show")
}

func TestPeriods(t *testing.T) {
	m := shown(80, 24, madeUp())
	for _, c := range []struct {
		key   string
		wants []string
	}{
		{"tab", []string{"$2.65 7 days", "~$0.5000 7 days", "~$3.15 7 days┌─╮", "[7 days]"}},
		{"tab", []string{"$8.25 30 days", "~$9.35 30 days┌─╮", "[30 days]"}},
		{"tab", []string{"$0.4200 today", "[today]"}},
		{"3", []string{"[30 days]"}},
		{"2", []string{"[7 days]"}},
		{"1", []string{"[today]"}},
	} {
		press(m, c.key)
		contains(t, screenText(t, m), c.wants...)
	}
}

// The days of the period stand out in the chart, without colour too.
func TestTheChartShowsThePeriod(t *testing.T) {
	m := shown(80, 24, madeUp())
	m.opts.NoColor = true
	dimmed := func() int { return len(regexp.MustCompile("\x1b\\[2m[⠁-⣿]").FindAllString(m.View().Content, -1)) }
	today := dimmed()
	press(m, "2")
	week := dimmed()
	press(m, "3")
	if month := dimmed(); today == 0 || week != 0 || month != 0 {
		t.Errorf("dimmed columns: %d today, %d in 7 days, %d in 30", today, week, month)
	}

	// With colours, the other days keep those of their providers.
	m.opts.NoColor, m.profile = false, colorprofile.TrueColor
	k := m.look()
	shows := func(s style) bool { return strings.Contains(m.View().Content, "\x1b["+k.codes(s)+"m⣿") }
	for _, c := range []struct {
		key  string
		away bool
	}{{"1", true}, {"2", false}, {"3", false}} {
		press(m, c.key)
		if !shows(style{role: spendRole, faded: true}) || shows(style{role: spendRole, away: true}) != c.away {
			t.Errorf("wrong colours with %s", c.key)
		}
	}
}

func TestTwoCurrenciesAreNeverAdded(t *testing.T) {
	providers := madeUp()
	providers[2].Balances = []store.Balance{balance("EUR", 5_000_000)}
	providers[2].Spend = []status.Spend{spending("EUR", true, [3]money.Micros{1_000_000, 1_000_000, 1_000_000}, 1_000_000)}
	m := shown(100, 30, providers)
	// Claude Code has no spend: the chart is in the first currency.
	contains(t, screenText(t, m), "┐spend per day (UTC), EUR (also USD)┌", "~€1.00 today┌─╮", "~€1.00 today     €5.00 left")
	// Else in that of the selected provider.
	press(m, "j", "j")
	contains(t, screenText(t, m), "┐spend per day (UTC), USD (also EUR)┌", "$0.4200 today┌─╮")
}

// An amount that lacks a part, or is an estimate, is marked in the title.
func TestTheTotalOfTheChartIsMarked(t *testing.T) {
	providers := madeUp()
	providers[2].Spend[0].Total[0] = status.Amount{}
	contains(t, screenText(t, shown(80, 24, providers)), "$0.4200+ today┌─╮")

	// Counted only from some time on.
	providers = madeUp()
	providers[2].Spend[0].Total[0].Since = ago(time.Hour)
	contains(t, screenText(t, shown(80, 24, providers)), "~$0.5000+ today┌─╮", "~$0.0800+ today")
}

func TestManyProvidersInALowWindow(t *testing.T) {
	var providers []status.Provider
	for i := range 12 {
		providers = append(providers, status.Provider{ID: fmt.Sprint(i), Name: fmt.Sprintf("Provider %02d", i), View: store.View{
			Balances: []store.Balance{balance("USD", 1_000_000)}, Reads: reads("balance"),
		}, Spend: []status.Spend{spending("USD", false, [3]money.Micros{1, 2, 3})}})
	}
	// The chart goes first, then the empty lines, then the list scrolls.
	// Those after the third share a colour, and a name in the legend.
	contains(t, screenText(t, shown(80, 40, providers)), "spend per day", "Provider 11", "■ Provider 02  ■ others")
	text := screenText(t, shown(80, 27, providers))
	lacks(t, text, "spend per day")
	contains(t, text, "Provider 11", "│                                                                              │")
	text = screenText(t, shown(80, 15, providers))
	contains(t, text, "Provider 11")
	lacks(t, text, "│                                                                              │", "more")
	m := shown(80, 8, providers)
	contains(t, screenText(t, m), "Provider 00", "↓ more")
	for i := range 12 {
		contains(t, screenText(t, m), fmt.Sprintf("▌ Provider %02d", i))
		press(m, "j")
	}
	contains(t, screenText(t, m), "▌ Provider 11", "↑ more")
	lacks(t, screenText(t, m), "↓ more")
}

func TestNarrowWindows(t *testing.T) {
	spark, barCell := "▁▁▂▅█▂▇", "■"
	for _, c := range []struct {
		w             int
		charts, chart bool
		bars          bool
	}{
		{80, true, true, true}, {60, false, true, true}, {59, false, false, true}, {40, false, false, true}, {24, false, false, false},
	} {
		text := screenText(t, shown(c.w, 40, madeUp()))
		for what, there := range map[string]bool{spark: c.charts, "spend per day": c.chart, "24h ago": c.chart, barCell: c.bars} {
			if strings.Contains(text, what) != there {
				t.Errorf("%d columns: %q there is %v:\n%s", c.w, what, !there, text)
			}
		}
		// The numbers stay.
		contains(t, text, "74%", "1h 20m", "$0.4200", "$7.10", "~$0.0800")
	}
	contains(t, screenText(t, shown(10, 3, madeUp())), "74%")
}

func TestColors(t *testing.T) {
	providers := madeUp()
	providers[0].Quotas = []store.Quota{
		quota("a", used(69.4), time.Hour, 0), quota("b", used(69.6), time.Hour, 0), quota("c", used(89.9), time.Hour, 0),
	}
	providers[0].Reads = append(providers[0].Reads, store.ReadStatus{Source: "usage command", Problem: "made-up", TriedAt: testNow})
	m := shown(100, 40, providers)

	// The colours of the theme, on its background.
	ayu := look{theme: &themes[0], background: true}
	code := func(r role, bold bool) string { return "\x1b[" + ayu.codes(style{role: r, bold: bold}) + "m" }
	if got, want := ayu.codes(style{role: limitRole, bold: true}), "1;38;2;149;230;203;48;2;11;14;20"; got != want {
		t.Errorf("codes %q, want %q", got, want)
	}
	contains(t, m.View().Content, code(limitRole, true)+"69%", code(warnRole, true)+"70%", code(badRole, true)+"90%",
		code(badRole, false)+"! usage command: made-up")

	sgr := regexp.MustCompile("\x1b\\[([0-9;]*)m")
	check := func(allowed string) {
		t.Helper()
		for _, keys := range [][]string{{}, {"enter"}, {"?"}} {
			press(m, keys...)
			content := m.View().Content
			for _, found := range sgr.FindAllStringSubmatch(content, -1) {
				if found[1] == "" {
					continue // the end of a style
				}
				for code := range strings.SplitSeq(found[1], ";") {
					if !slices.Contains(strings.Fields(allowed), code) {
						t.Errorf("code %q", code)
					}
				}
			}
			// Nothing but those codes.
			if strings.Contains(sgr.ReplaceAllString(content, ""), "\x1b") {
				t.Errorf("other sequences in %q", content)
			}
			press(m, "esc")
		}
	}
	// Bold, dim and the sixteen colours of the terminal.
	m.Update(tea.ColorProfileMsg{Profile: colorprofile.ANSI})
	contains(t, m.View().Content, "\x1b[1;32m69%", "\x1b[1;33m70%", "\x1b[1;31m90%", "\x1b[31m! usage command: made-up")
	check(" 1 2 31 32 33 34 35 36")
	m.opts.NoColor = true
	check(" 1 2")
}

func TestTextsCannotControlTheTerminal(t *testing.T) {
	bad := "x\x1b]0;made-up\a\x1b[2J\r\n\u009b31m\u202e"
	p := status.Provider{ID: "bad", Name: bad, Plan: bad, Hint: bad, View: store.View{
		Subscription: subscription(provider.SubActive, bad),
		Quotas:       []store.Quota{quota(bad, used(1), time.Hour, 0)},
		Balances:     []store.Balance{balance(bad, 1)},
		Reads:        []store.ReadStatus{{Source: bad, Label: bad, Problem: bad, TriedAt: testNow}},
	}, Spend: []status.Spend{spending(bad, false, [3]money.Micros{1, 2, 3})}}
	p.Spend[0].Keys = []status.KeySpend{{Label: bad}}
	m := shown(100, 40, []status.Provider{p, {ID: "new", Name: bad, Hint: bad}})
	m.loadErr, m.note, m.noteUntil = errors.New(bad), "", testNow
	for _, keys := range [][]string{{}, {"enter"}, {"esc", "j", "enter"}} {
		press(m, keys...)
		text := screenText(t, m)
		if strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) }) {
			t.Errorf("unsafe text: %q", text)
		}
	}
	m.note, m.noteUntil = bad, testNow.Add(time.Second)
	if text := screenText(t, m); strings.ContainsAny(text, "\x1b\r\a") {
		t.Errorf("unsafe note: %q", text)
	}
}

func TestDetails(t *testing.T) {
	providers := madeUp()
	providers[1].Subscription, providers[1].Quotas = subscription(provider.SubInactive, ""), nil
	m := shown(80, 24, providers)
	press(m, "j", "j", "enter")
	text := screenText(t, m)
	contains(t, text, "╭─┐NanoGPT┌", "esc back", "balance $7.10    PAYG, no subscription    last read 2m ago",
		"spend       today     7 days    30 days",
		"work      $0.3100   $1.90     $6.20", "home      $0.1100   $0.7500   $2.05", "total     $0.4200   $2.65     $8.25")
	// The age of a row is shown when it is not that at the top.
	lacks(t, text, "$6.20   read", "read 1h ago")
	press(m, "esc", "k", "enter")
	contains(t, screenText(t, m), "Mistral", "12%", "resets in 9d", "2m ago")
	press(m, "esc", "j", "j", "enter")
	contains(t, screenText(t, m), "DeepSeek", "~$0.0800", "~ is an estimate from the changes of the")

	providers[1].Spend[0].Keys[0].ReadAt = ago(time.Hour)
	providers[1].Spend[0].Total[2].Since = ago(24 * time.Hour)
	m.Update(loadedMsg{providers: providers})
	press(m, "esc", "k", "enter")
	contains(t, screenText(t, m), "read 1h ago", "counted since 9 Jan 12:00")
}

// text is the line without its styles.
func (l line) text() string {
	var out strings.Builder
	for _, s := range l {
		out.WriteString(s.text)
	}
	return out.String()
}

// A day without spend is one on which nothing can be missing.
func TestADayThatIsNotFullyKnownIsNotZero(t *testing.T) {
	zero := status.Amount{Known: true}
	partial := status.Amount{Known: true, Partial: true}
	some := status.Amount{Value: 10, Known: true, Partial: true}
	unread := status.Amount{Partial: true}
	if got := sparkline([]status.Amount{{}, zero, partial, unread, some}, 2, spendRole).text(); got != "  ··????██" {
		t.Errorf("small chart %q", got)
	}

	// The same day, known for one provider and not for another.
	providers := allZero()
	m := shown(80, 24, providers)
	contains(t, screenText(t, m), "·")
	lacks(t, aboveTheKeys(screenText(t, m)), "?")
	providers[2].Spend[0].Daily[status.ChartDays-2] = status.Amount{}
	text := screenText(t, shown(80, 24, providers))
	contains(t, text, "?")
	if got := strings.Count(zeroRow(text), "?"); got != 1 {
		t.Errorf("%d unknown days:\n%s", got, text)
	}
}

// allZero is madeUp with nothing spent on any day.
func allZero() []status.Provider {
	providers := madeUp()
	for i := range providers {
		for j := range providers[i].Spend {
			for d := range providers[i].Spend[j].Daily {
				providers[i].Spend[j].Daily[d] = known(0)
			}
		}
	}
	return providers
}

// zeroRow is the lowest line of the chart.
func zeroRow(text string) string {
	for l := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(strings.TrimLeft(l, "│ "), "$0.00 ") {
			return l
		}
	}
	return ""
}

// aboveTheKeys is the screen without its last line, which has its own "?".
func aboveTheKeys(text string) string { return text[:max(strings.LastIndex(text, "\n"), 0)] }

// since makes the spend known only from that many days ago.
func since(s *status.Spend, days int) {
	first := status.ChartDays - 1 - days
	for i := range first {
		s.Daily[i] = status.Amount{}
	}
	s.Daily[first].Since = ago(time.Duration(days) * 24 * time.Hour)
	s.Daily[first].Partial = true
}

func TestSpendCountedFrom(t *testing.T) {
	const one = "DeepSeek is counted from 9 Jan: what it cost before is not known"
	const two = "Mistral is counted from 8 Jan, DeepSeek from 9 Jan: what they cost before is not known"

	// The only line of days: those before DeepSeek do not spoil the others.
	providers := allZero()
	since(&providers[2].Spend[0], 1)
	text := screenText(t, shown(100, 30, providers))
	contains(t, text, one)
	// Its first day is known only in part, so it is not zero.
	if row := zeroRow(text); strings.Count(row, "·") != 6 || strings.Count(row, "?") != 1 {
		t.Errorf("lowest line %q", row)
	}

	// Two of them.
	providers[3].Spend = []status.Spend{spending("USD", true, [3]money.Micros{})}
	since(&providers[3].Spend[0], 2)
	text = screenText(t, shown(100, 30, providers))
	contains(t, strings.Join(strings.Fields(strings.ReplaceAll(text, "│", "")), " "), two)

	// Not needed.
	lacks(t, screenText(t, shown(100, 30, madeUp())), "counted from", "not counted")

	// Only if it concerns the days shown: also if it is the first of them,
	// which is known only in part.
	for _, c := range []struct {
		days        int
		week, month bool
	}{{5, true, true}, {6, true, true}, {7, false, true}, {29, false, true}} {
		providers := madeUp()
		since(&providers[2].Spend[0], c.days)
		m := shown(100, 30, providers)
		for key, there := range map[string]bool{"1": c.week, "2": c.week, "3": c.month} {
			press(m, key)
			if got := strings.Contains(screenText(t, m), "is counted from"); got != there {
				t.Errorf("%d days ago, period %s: the line is there %v", c.days, key, got)
			}
		}
	}

	// An unknown day after the first one stays unknown.
	providers = allZero()
	since(&providers[2].Spend[0], 3)
	providers[2].Spend[0].Daily[status.ChartDays-2] = status.Amount{}
	if row := zeroRow(screenText(t, shown(100, 30, providers))); strings.Count(row, "?") != 2 {
		t.Errorf("lowest line %q", row)
	}

	// Before any provider is known, the days are blank, in the small charts too.
	alone := []status.Provider{allZero()[2]}
	since(&alone[0].Spend[0], 2)
	text = screenText(t, shown(100, 30, alone))
	if row := zeroRow(text); strings.Count(row, "·") != 2 || strings.Count(row, "?") != 1 {
		t.Errorf("lowest line %q", row)
	}
	contains(t, text, "spend"+strings.Repeat(" ", 2+status.ChartDays-3)+"?··  ")
}

// A key that was never read is not counted, and the chart says so.
func TestSpendThatWasNeverRead(t *testing.T) {
	providers := allZero()
	providers[1].Spend = []status.Spend{{Currency: "USD"}}
	text := screenText(t, shown(100, 30, providers))
	contains(t, text, "NanoGPT is not counted: what it cost is not known", "~$0.0800+ today")
	lacks(t, aboveTheKeys(text), "?")
}

// The last line can be reached in every window.
func TestScrollingToTheEnd(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {40, 10}, {23, 20}, {20, 2}, {20, 1}} {
		for _, c := range []struct{ last, open string }{{"limits.", "?"}, {"$8.25", "enter"}} {
			m := shown(size[0], size[1], madeUp())
			press(m, "j", "j", c.open)
			for range 200 {
				press(m, "down")
				screenText(t, m)
			}
			contains(t, screenText(t, m), c.last)
		}
	}
}

// The window is used up to its last column and line.
func TestTheWholeWindowIsUsed(t *testing.T) {
	for _, size := range [][2]int{{24, 4}, {50, 15}, {60, 20}, {80, 24}, {100, 30}, {139, 40}, {140, 40}, {150, 40}, {254, 70}, {300, 90}} {
		for _, providers := range [][]status.Provider{nil, madeUp(), madeUp()[:1]} {
			m := shown(size[0], size[1], providers)
			// A background would fill the gaps.
			m.opts.NoColor = true
			for _, keys := range [][]string{{}, {"3"}, {"enter"}, {"esc", "?"}} {
				press(m, keys...)
				lines := strings.Split(screenText(t, m), "\n")
				if len(lines) != size[1] {
					t.Errorf("%v %q: %d lines", size, keys, len(lines))
					continue
				}
				first := 0
				if size[1] >= headerFrom {
					first = 1
				}
				// Between the first line and the keys there are only boxes.
				for _, l := range lines[first : len(lines)-1] {
					if ansi.StringWidth(l) != size[0] {
						t.Errorf("%v %q: short line %q in\n%s", size, keys, l, strings.Join(lines, "\n"))
						break
					}
				}
			}
		}
	}
}

// Nothing overflows at any size. Not every combination, to keep it quick.
func TestNoSizeOverflows(t *testing.T) {
	late := madeUp()
	since(&late[2].Spend[0], 3)
	late[1].Spend = []status.Spend{{Currency: "USD"}}
	check := func(w, h int) {
		// All of them, and a single one.
		for _, providers := range [][]status.Provider{late, late[1:2]} {
			m := shown(w, h, providers)
			for _, keys := range [][]string{{"j", "j"}, {"3"}, {"enter"}} {
				press(m, keys...)
				screenText(t, m)
			}
		}
	}
	// Every width at a few heights, and every height at a few widths.
	for w := 1; w <= 260; w++ {
		for _, h := range []int{3, 16, 40} {
			check(w, h)
		}
	}
	for h := 1; h <= 75; h++ {
		for _, w := range []int{23, 80, 140} {
			check(w, h)
		}
	}
}

func TestTheFirstLine(t *testing.T) {
	c := &clock{now: testNow}
	m := shown(80, 24, madeUp())
	m.opts.now = c.Now
	first := func() string { return strings.SplitN(screenText(t, m), "\n", 2)[0] }
	// The periods, and the time at the edge but for one column.
	contains(t, first(), " burntop ", "[today]  7 days  30 days     12:00")
	if got := ansi.StringWidth(strings.TrimRight(first(), " ")); got != 79 {
		t.Errorf("%d columns", got)
	}
	lacks(t, first(), "refresh")
	m.refreshing = true
	contains(t, first(), "30 days     refreshing…   12:00")
	lacks(t, screenText(t, m)[len(first()):], "refreshing")
	m.Update(refreshedMsg{})
	contains(t, first(), "refreshed just now   12:00")
	c.add(2 * time.Minute)
	contains(t, first(), "refreshed 2m ago   12:02")
	// A low window has no room for it.
	m.Update(tea.WindowSizeMsg{Width: 80, Height: headerFrom - 1})
	lacks(t, screenText(t, m), "burntop", "refreshed")
	m.refreshing = true
	contains(t, screenText(t, m), "refreshing…")
	// Nor does a narrow one.
	m.Update(tea.WindowSizeMsg{Width: 20, Height: 20})
	contains(t, screenText(t, m), "burntop", "refreshing…")
}

func TestTheDetailsBesideTheList(t *testing.T) {
	m := shown(150, 40, madeUp())
	// The line of the screen with the top or the bottom of both boxes.
	both := func(corners string) int {
		return slices.IndexFunc(strings.Split(screenText(t, m), "\n"), func(l string) bool { return strings.Contains(l, corners) })
	}
	contains(t, screenText(t, m), "╮╭─┐Claude Code┌", "resets in 1h 20m")
	if top, bottom := both("╮╭─"), both("╯╰"); top != 1 || bottom != 11 {
		t.Errorf("boxes from line %d to %d", top, bottom)
	}
	press(m, "j", "j")
	contains(t, screenText(t, m), "╮╭─┐NanoGPT┌", "work      $0.3100")
	lacks(t, screenText(t, m), "↓ more", "⏎ for all")

	// Narrower, the details are only on their page.
	lacks(t, screenText(t, shown(besideFrom-1, 40, madeUp())), "╮╭─┐Claude Code┌", "resets in")

	// What does not fit is shown, and is on the page.
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 8})
	contains(t, screenText(t, m), "╮╭─┐NanoGPT┌", "⏎ for all", "↓ more")
	lacks(t, screenText(t, m), "$8.25   ")
	press(m, "enter")
	lacks(t, screenText(t, m), "providers")
	for range 20 {
		press(m, "down")
		screenText(t, m)
	}
	contains(t, screenText(t, m), "$8.25")
	press(m, "esc")
	contains(t, screenText(t, m), "╮╭─┐NanoGPT┌")
}

func TestASingleProvider(t *testing.T) {
	all := madeUp()
	for _, p := range all {
		// In a wide window its details take the place of the list.
		text := screenText(t, shown(150, 45, []status.Provider{p}))
		contains(t, text, "╭─┐"+p.Name+"┌", "last read")
		lacks(t, text, "┐providers┌", "▌", "⏎ for all")
		for _, s := range p.Spend {
			contains(t, text, status.Money(s.Total[2].Value, s.Currency), "┐spend per day (UTC)┌")
		}
		if n := strings.Count(text, "resets in"); n != len(p.Quotas) {
			t.Errorf("%s: %d quotas, not %d, in\n%s", p.Name, n, len(p.Quotas), text)
		}

		// Narrower there is only the list.
		text = screenText(t, shown(besideFrom-1, 45, []status.Provider{p}))
		contains(t, text, "┐providers┌", "▌ "+p.Name)
		lacks(t, text, "last read")

		// So there is in a low window, but only if a chart fits under it and
		// not under the details, or if they do not fit at all.
		body := slices.DeleteFunc(details(p, 146, 150, testNow), func(l line) bool { return l == nil })
		lists := 0
		for h := 15; h > frameHeight; h-- {
			text := screenText(t, shown(150, h, []status.Provider{p}))
			fits := len(body)+2 <= h-1 // without the keys
			chart := strings.Count(text, "╭─┐") > 1
			if strings.Contains(text, "┐providers┌") {
				if fits && !chart {
					t.Errorf("%s: %d lines, the list without a chart in\n%s", p.Name, h, text)
				}
				if chart {
					lists++
				}
			} else if !strings.Contains(text, "last read") {
				t.Errorf("%s: %d lines, no details in\n%s", p.Name, h, text)
			}
		}
		if lists == 0 {
			t.Errorf("%s: never the list with a chart", p.Name)
		}
	}

	// Its bars are as wide as the window, and its page is still there.
	m := shown(200, 45, all[:1])
	longest := 0
	for _, l := range strings.Split(screenText(t, m), "\n") {
		if strings.Contains(l, "74%  resets in") {
			longest = strings.Count(l, "■")
		}
	}
	if longest < 2*maxBar {
		t.Errorf("a bar of %d cells in\n%s", longest, screenText(t, m))
	}
	press(m, "enter")
	contains(t, screenText(t, m), "esc back", "resets in 1h 20m")

	// Without values it says how to get them.
	none := status.Provider{ID: "claude", Name: "Claude Code", Hint: "run burntop setup claude"}
	contains(t, screenText(t, shown(150, 45, []status.Provider{none})), "╭─┐Claude Code┌", "no data yet: run burntop setup claude")

	// With another one there is the list again.
	contains(t, screenText(t, shown(150, 45, all[:2])), "┐providers┌", "╮╭─┐Claude Code┌")
}

func TestASingleProviderInALowWindow(t *testing.T) {
	nano := madeUp()[1:2]
	// First go the empty lines, then the limits, and only then the details.
	for _, c := range []struct {
		height                int
		details, empty, limit bool
	}{{45, true, true, true}, {30, true, false, true}, {24, true, false, false}, {18, true, false, false}, {17, false, false, false}} {
		text := screenText(t, shown(150, c.height, nano))
		contains(t, text, "┐spend per day (UTC)┌", "$7.10")
		_, first, _ := strings.Cut(text, "┌")
		top, _, _ := strings.Cut(first, "╰")
		for what, got := range map[string][2]bool{
			"details":     {strings.Contains(text, "  work ") && strings.Contains(text, "last read"), c.details},
			"empty lines": {strings.Contains(top, "│"+strings.Repeat(" ", 148)+"│"), c.empty},
			"limits":      {strings.Contains(text, "┐NanoGPT week┌"), c.limit},
		} {
			if got[0] != got[1] {
				t.Errorf("%d lines: %s is %v in\n%s", c.height, what, got[0], text)
			}
		}
	}
}

func TestASingleProviderWithMissingData(t *testing.T) {
	spend := spending("USD", false, [3]money.Micros{420_000, 2_650_000, 8_250_000}, 420_000)
	euro := spend
	euro.Currency = "EUR"
	for name, c := range map[string]struct {
		view  store.View
		spend []status.Spend
		want  []string
	}{
		"nothing":         {store.View{Reads: reads("quota")}, nil, []string{"│ unknown  "}},
		"no quota":        {store.View{Reads: reads("quota"), Subscription: subscription(provider.SubActive, "Plan")}, nil, []string{"Plan", "quota unknown"}},
		"no subscription": {store.View{Reads: reads("quota"), Subscription: subscription(provider.SubInactive, "")}, nil, []string{"no subscription"}},
		"no balance":      {store.View{Reads: reads("spend")}, []status.Spend{spend}, []string{"$8.25", "balance unknown"}},
		"no spend":        {store.View{Reads: reads("balance"), Balances: []store.Balance{balance("USD", 7_100_000)}}, nil, []string{"balance $7.10", "spend unknown"}},
		"two currencies": {store.View{Reads: reads("balance"), Balances: []store.Balance{balance("USD", 7_100_000)}}, []status.Spend{euro},
			[]string{"balance EUR unknown", "spend USD unknown"}},
	} {
		p := status.Provider{ID: "made-up", Name: "Made up", View: c.view, Spend: c.spend}
		text := screenText(t, shown(150, 45, []status.Provider{p}))
		contains(t, text, append(c.want, "╭─┐Made up┌")...)
		if name == "nothing" {
			continue
		}
		lacks(t, text, "│ unknown  ")
	}
	// What is known has no such line.
	for _, p := range madeUp() {
		lacks(t, screenText(t, shown(150, 45, []status.Provider{p})), "unknown")
	}
}

func TestTheChartOfTheSpend(t *testing.T) {
	// testNow is Thursday 10 January.
	week := []string{"Fri 4", "Sat 5", "Sun 6", "Mon 7", "Tue 8", "Wed 9", "today"}

	for _, size := range [][2]int{{100, 30}, {150, 40}, {254, 68}} {
		m := shown(size[0], size[1], madeUp())
		for _, c := range []struct{ key, total string }{{"1", "~$0.5000 today"}, {"2", "~$3.15 7 days"}} {
			press(m, c.key)
			text := screenText(t, m)
			contains(t, text, c.total+"┌─╮")
			contains(t, text, week...)
			// The amounts are above their columns.
			contains(t, text, "$0.6000", "$0.3000", "~$0.5000")
			lacks(t, text, "Dec")
			if n := strings.Count(text, "spend per day"); n != 1 {
				t.Errorf("%v: %d charts", size, n)
			}
		}
		press(m, "3")
		contains(t, screenText(t, m), "~$9.35 30 days┌─╮", " Dec ")
		lacks(t, screenText(t, m), "Wed 9")
	}

	// Without a first line, the periods are in the frame, with the total.
	contains(t, screenText(t, shown(100, 15, madeUp()[2:3])),
		"┐spend: ~$0.0800 today┌", "┐[today]  7 days  30 days┌─╮", "■ DeepSeek")

	// The smallest spend has a dot.
	providers := allZero()
	providers[2].Spend[0].Daily[status.ChartDays-1] = known(1)
	providers[2].Spend[0].Daily[status.ChartDays-2] = known(9_000_000)
	row := zeroRow(screenText(t, shown(100, 30, providers)))
	if !strings.Contains(row, "⣀⣀") || !strings.Contains(row, "⣿⣿") || strings.Count(row, "·") != 5 {
		t.Errorf("lowest line %q", row)
	}
}

// A month under each bar, if it fits, else a week.
func TestTheSmallCharts(t *testing.T) {
	column := func(l string, cell string) int {
		before, _, found := strings.Cut(l, cell)
		if !found {
			return -1
		}
		return ansi.StringWidth(before)
	}
	providers := allZero()
	text := screenText(t, shown(254, 70, providers))
	contains(t, text, "spend  "+strings.Repeat("·", 2*status.ChartDays))
	lines := strings.Split(text, "\n")
	bars := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "■") })
	spend := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "spend  ·") })
	if a, b := column(lines[bars], "■"), column(lines[spend], "·"); a != b {
		t.Errorf("the bar starts at %d, the chart at %d", a, b)
	}
	// The chart is as wide as the bar: the longest spend starts where the
	// percentages do.
	month := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "~$0.0800") })
	list, _, _ := strings.Cut(lines[bars], "││") // without the details beside
	if a, b := column(list, "■")+strings.Count(list, "■"), column(lines[month], "~$0.0800")-2; a != b {
		t.Errorf("the bar ends at %d, the chart at %d", a, b)
	}

	text = screenText(t, shown(80, 24, providers))
	contains(t, text, "spend  "+strings.Repeat("·", sparkDays)+"   ")
	lacks(t, text, strings.Repeat("·", sparkDays+1)+"   $")
}

func TestTheColourChangesAlongABar(t *testing.T) {
	for _, c := range []struct {
		percent float64
		want    string
	}{
		{0, "\x1b[2m■■■■■■■■■■\x1b[m"},
		{70, "\x1b[32m■■■■■■■\x1b[m\x1b[2m■■■\x1b[m"},
		{80, "\x1b[32m■■■■■■■\x1b[m\x1b[33m■\x1b[m\x1b[2m■■\x1b[m"},
		{100, "\x1b[32m■■■■■■■\x1b[m\x1b[33m■■\x1b[m\x1b[31m■\x1b[m"},
		{150, "\x1b[32m■■■■■■■\x1b[m\x1b[33m■■\x1b[m\x1b[31m■\x1b[m"},
	} {
		if got := bar(&c.percent, 10).render(sixteen); got != c.want {
			t.Errorf("%v%%: %q, want %q", c.percent, got, c.want)
		}
	}
	// A short bar has all the colours too.
	full := 100.0
	for w := minBar; w < 10; w++ {
		for _, color := range []string{"\x1b[32m■", "\x1b[33m■", "\x1b[31m■"} {
			if got := bar(&full, w).render(sixteen); !strings.Contains(got, color) {
				t.Errorf("%d squares: %q has no %q", w, got, color)
			}
		}
	}
}

// Without colours, what is full and what is empty still differ.
func TestNoColor(t *testing.T) {
	half := 50.0
	if got := bar(&half, 4).render(look{}); got != "■■\x1b[2m□□\x1b[m" {
		t.Errorf("bar %q", got)
	}
	for _, size := range [][2]int{{80, 24}, {150, 40}, {40, 30}} {
		m := shown(size[0], size[1], madeUp())
		contains(t, screenText(t, m), "▌ Claude Code")
		lacks(t, screenText(t, m), "□")
		m.opts.NoColor = true
		contains(t, screenText(t, m), "▌ Claude Code", "■", "□")
	}
}

// The amounts are above all the columns, or above none.
func TestTheAmountsAboveTheColumns(t *testing.T) {
	providers := madeUp()
	daily := &providers[1].Spend[0].Daily
	*daily = [status.ChartDays]status.Amount{}
	providers[2].Spend = nil
	for i := range daily {
		daily[i] = known(0)
	}
	daily[status.ChartDays-1] = known(1_250_000)
	daily[status.ChartDays-3] = status.Amount{Value: 750_000, Known: true, Partial: true}
	contains(t, screenText(t, shown(80, 24, providers)), "$1.25", "$0.7500+")
	// Not even the one that fits.
	text := screenText(t, shown(63, 24, providers))
	contains(t, text, "spend per day")
	lacks(t, text, "$1.25", "$0.7500+")

	// An estimate says that it is one, and no more.
	providers[1].Spend[0].Estimated = true
	text = screenText(t, shown(80, 24, providers))
	contains(t, text, "~$0.7500 ")
	lacks(t, text, "~$0.7500+")

	// Unless the spend of another provider is missing from it.
	providers[2].Spend = []status.Spend{{Currency: "USD", ReadAt: testNow}}
	other := &providers[2].Spend[0].Daily
	for i := range other {
		other[i] = known(0)
	}
	other[status.ChartDays-3] = status.Amount{Partial: true}
	contains(t, screenText(t, shown(100, 30, providers)), "~$0.7500+", "~$1.25 ")
}

func TestTheScaleIsCloseToTheHighest(t *testing.T) {
	for _, c := range [][2]money.Micros{{0, 100}, {1, 100}, {149, 150}, {2_100_000, 2_500_000}, {2_600_000, 3_000_000}, {3_000_000, 3_000_000}, {4_100_000, 5_000_000}, {8_000_001, 10_000_000}, {10_000_001, 15_000_000}} {
		if got := roundUp(c[0]); got != c[1] {
			t.Errorf("roundUp(%d) = %d, want %d", c[0], got, c[1])
		}
	}
}

// sixteen is the look that follows the colours of the terminal.
var sixteen = look{theme: terminalTheme}

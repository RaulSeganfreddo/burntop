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
		}},
		{ID: "nanogpt", Name: "NanoGPT", View: store.View{
			Subscription: subscription(provider.SubActive, ""),
			Quotas:       []store.Quota{quota("week", used(41), 72*time.Hour, 2*time.Minute)},
			Balances:     []store.Balance{balance("USD", 7_100_000)},
			Reads:        reads(provider.SourceBalance, provider.SourceQuota, provider.SourceSpend),
		}, Spend: []status.Spend{nano}},
		{ID: "deepseek", Name: "DeepSeek", View: store.View{
			Balances: []store.Balance{balance("USD", 3_550_000)},
			Reads:    reads(provider.SourceBalance),
		}, Spend: []status.Spend{spending("USD", true, [3]money.Micros{80_000, 500_000, 1_100_000}, 10_000, 10_000, 90_000, 30_000, 10_000, 70_000, 80_000)}},
		{ID: "mistral", Name: "Mistral", View: store.View{
			Subscription: subscription(provider.SubActive, "EDU"),
			Quotas:       []store.Quota{quota("month", used(12), 216*time.Hour, 2*time.Minute)},
			Reads:        reads(provider.SourceSubscription, provider.SourceQuota),
		}},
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
		"› Claude Code Pro", "Mistral     EDU", "NanoGPT     Sub+PAYG", "DeepSeek    PAYG",
		"74%  1h 20m  now", "38%  3d 4h", "12%  9d", "$0.4200 today   $7.10 left", "~$0.0800 today   $3.55 left",
		"spend per day: ~$0.5000", "[today]  7 days  30 days",
		"↑↓ select   ⏎ details   tab period   r refresh   ? help   q quit", "■", "▁▁▂▅█▂▇")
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
	contains(t, text, "unknown today", "$2.00 left", "PAYG", "spend per day: unknown", "???????")
	lacks(t, text, "$0.00 today")
	text = one(status.Provider{View: store.View{Reads: read}, Spend: []status.Spend{spending("USD", false, [3]money.Micros{}, 0)}})
	contains(t, text, "$0.00 today", "balance unknown", "·······")

	// Above the whole allowance: the bar is full, the number is true.
	text = one(status.Provider{View: store.View{Quotas: []store.Quota{quota("5h", used(150), time.Hour, 0)}, Reads: read}})
	contains(t, text, "150%", "■■■■■■■■■■")
	if strings.Contains(strings.SplitN(text, "\n", 3)[1], "··") {
		t.Errorf("the bar is not full:\n%s", text)
	}

	contains(t, screenText(t, shown(80, 24, nil)), "Nothing to show")
}

func TestPeriods(t *testing.T) {
	m := shown(80, 24, madeUp())
	for _, c := range []struct {
		key   string
		wants []string
	}{
		{"tab", []string{"$2.65 7 days", "~$0.5000 7 days", "spend per day: ~$3.15", "[7 days]"}},
		{"tab", []string{"$8.25 30 days", "spend per day: ~$9.35", "[30 days]"}},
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
	dimmed := func() int { return strings.Count(m.View().Content, "\x1b[2m·\x1b[m") }
	today := dimmed()
	press(m, "2")
	week := dimmed()
	press(m, "3")
	if month := dimmed(); month != 0 || week == 0 || today < week {
		t.Errorf("dimmed days: %d today, %d in 7 days, %d in 30", today, week, month)
	}
}

func TestTwoCurrenciesAreNeverAdded(t *testing.T) {
	providers := madeUp()
	providers[2].Balances = []store.Balance{balance("EUR", 5_000_000)}
	providers[2].Spend = []status.Spend{spending("EUR", true, [3]money.Micros{1_000_000, 1_000_000, 1_000_000}, 1_000_000)}
	m := shown(100, 30, providers)
	// Claude Code has no spend: the chart is in the first currency.
	contains(t, screenText(t, m), "spend per day, EUR (also USD): ~€1.00", "~€1.00 today   €5.00 left")
	// Else in that of the selected provider.
	press(m, "j", "j")
	contains(t, screenText(t, m), "spend per day, USD (also EUR): $0.4200")
}

// An amount that lacks a part, or is an estimate, is marked in the title.
func TestTheTotalOfTheChartIsMarked(t *testing.T) {
	providers := madeUp()
	providers[2].Spend[0].Total[0] = status.Amount{}
	contains(t, screenText(t, shown(80, 24, providers)), "spend per day: $0.4200+")

	// Counted only from some time on.
	providers = madeUp()
	providers[2].Spend[0].Total[0].Since = ago(time.Hour)
	contains(t, screenText(t, shown(80, 24, providers)), "spend per day: ~$0.5000+", "~$0.0800+ today")
}

func TestManyProvidersInALowWindow(t *testing.T) {
	var providers []status.Provider
	for i := range 12 {
		providers = append(providers, status.Provider{ID: fmt.Sprint(i), Name: fmt.Sprintf("Provider %02d", i), View: store.View{
			Balances: []store.Balance{balance("USD", 1_000_000)}, Reads: reads("balance"),
		}, Spend: []status.Spend{spending("USD", false, [3]money.Micros{1, 2, 3})}})
	}
	// The chart goes first, then the empty lines, then the list scrolls.
	contains(t, screenText(t, shown(80, 40, providers)), "spend per day", "Provider 11")
	text := screenText(t, shown(80, 26, providers))
	lacks(t, text, "spend per day")
	contains(t, text, "Provider 11", "│                                                                              │")
	text = screenText(t, shown(80, 15, providers))
	contains(t, text, "Provider 11")
	lacks(t, text, "│                                                                              │", "more")
	m := shown(80, 8, providers)
	contains(t, screenText(t, m), "Provider 00", "↓ more")
	for i := range 12 {
		contains(t, screenText(t, m), fmt.Sprintf("› Provider %02d", i))
		press(m, "j")
	}
	contains(t, screenText(t, m), "› Provider 11", "↑ more")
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
		for what, there := range map[string]bool{spark: c.charts, "spend per day": c.chart, barCell: c.bars} {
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
	content := m.View().Content
	contains(t, content, "\x1b[32m69%", "\x1b[33m70%", "\x1b[31m90%", "\x1b[31m! usage command: made-up")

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
	// Bold, dim and four of the sixteen colours of the terminal.
	check(" 1 2 31 32 33 36")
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
	contains(t, text, "╭─ NanoGPT ─", "esc back", "balance $7.10    PAYG, no subscription    last read 2m ago",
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

// A day without spend is one on which nothing can be missing.
func TestADayThatIsNotFullyKnownIsNotZero(t *testing.T) {
	zero := status.Amount{Known: true}
	partial := status.Amount{Known: true, Partial: true}
	some := status.Amount{Value: 10, Known: true, Partial: true}
	if got := sparkline([]status.Amount{zero, partial, {}, some})[0].text; got != "·??█" {
		t.Errorf("small chart %q", got)
	}

	// The same day, known for one provider and not for another.
	providers := madeUp()
	for i := range providers {
		for j := range providers[i].Spend {
			providers[i].Spend[j].Daily = [status.ChartDays]status.Amount{}
			for d := range providers[i].Spend[j].Daily {
				providers[i].Spend[j].Daily[d] = zero
			}
		}
	}
	m := shown(80, 24, providers)
	if text := screenText(t, m); strings.Contains(text, "?  ") || strings.Contains(text, "? ·") {
		t.Errorf("a day is unknown:\n%s", text)
	}
	providers[2].Spend[0].Daily[status.ChartDays-2] = status.Amount{}
	contains(t, screenText(t, shown(80, 24, providers)), "· ? ·")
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

package dashboard

import (
	"cmp"
	"context"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/status"
)

const (
	// Often enough to show what the status line of Claude Code saves.
	loadEvery = 5 * time.Second
	// Counted from the end of a refresh, so that what it tried is old enough
	// to be tried again.
	refreshEvery = 5 * time.Minute
	// How long r is ignored after a refresh that it asked for.
	askAgain = 10 * time.Second
	// How long the answer to r stays in sight.
	noteFor = 8 * time.Second
)

// The screens.
const (
	listScreen = iota
	detailScreen
	helpScreen
)

type model struct {
	ctx  context.Context
	opts Options
	jobs *sync.WaitGroup

	width, height int

	providers []status.Provider // in the order of the list
	ranks     map[string]int    // of those with a spend, for their colours
	loaded    bool
	loadErr   error
	loading   bool
	reload    bool // the state changed while it was being loaded
	loadedAt  time.Time

	// The selection stays on the same provider when the order changes. cursor
	// is where it was, if the provider is gone.
	selected string
	cursor   int
	period   int // index in status.Periods
	screen   int
	scroll   int // of the details and the help

	refreshing  bool
	refreshedAt time.Time // when the last refresh ended
	asked       bool      // the refresh that is running was asked for
	again       bool      // r was pressed during one that was not
	refreshErr  error
	nextRefresh time.Time
	askedUntil  time.Time // r is ignored until then
	note        string
	noteStyle   style
	noteUntil   time.Time

	theme      int // index in themes
	background bool
	profile    colorprofile.Profile // what colours the terminal can show
}

type (
	tickMsg   struct{}
	loadedMsg struct {
		providers []status.Provider
		err       error
	}
	refreshedMsg struct {
		asked    bool
		note     string
		err      error
		panicked string
	}
)

func newModel(ctx context.Context, opts Options, jobs *sync.WaitGroup) *model {
	if opts.now == nil {
		// Without the monotonic clock, which stops while the computer sleeps.
		opts.now = func() time.Time { return time.Now().Round(0) }
	}
	return &model{ctx: ctx, opts: opts, jobs: jobs, theme: themeIndex(opts.Theme), background: !opts.NoBackground}
}

// look is how the screen is painted now. A terminal with sixteen colours has
// the theme made of them.
func (m *model) look() look {
	switch {
	case m.opts.NoColor, m.profile == colorprofile.ASCII, m.profile == colorprofile.NoTTY:
		return look{}
	case m.profile == colorprofile.ANSI:
		return look{theme: terminalTheme, background: m.background}
	}
	return look{theme: &themes[m.theme], background: m.background, indexed: m.profile == colorprofile.ANSI256}
}

// What the keys of the looks answer without colours.
const noColours = "there are no colours here: themes change nothing"

// tell shows a note at the bottom for a while.
func (m *model) tell(text string, s style) {
	m.note, m.noteStyle, m.noteUntil = text, s, m.opts.now().Add(noteFor)
}

// nextTheme goes to the theme by places further, and says how to keep it.
func (m *model) nextTheme(by int) {
	switch {
	case m.look().theme == nil:
		m.tell(noColours, bold)
	case m.profile == colorprofile.ANSI:
		m.tell("this terminal has 16 colours: only the terminal theme", bold)
	default:
		m.theme = (m.theme + by + len(themes)) % len(themes)
		name := themes[m.theme].name
		m.tell(fmt.Sprintf(`theme %s: to keep it, set theme = "%[1]s" under [dashboard]`, name), bold)
	}
}

// toggleBackground turns the background of the theme on or off.
func (m *model) toggleBackground() {
	switch k := m.look(); {
	case k.theme == nil:
		m.tell(noColours, bold)
		return
	case k.theme.code != nil:
		m.tell("this theme has the background of the terminal", bold)
		return
	}
	m.background = !m.background
	state := "off"
	if m.background {
		state = "on"
	}
	m.tell(fmt.Sprintf("background %s: to keep it, set background = %v under [dashboard]", state, m.background), bold)
}

// Init implements tea.Model.
func (m *model) Init() tea.Cmd {
	return tea.Batch(m.load(), m.refresh(true), tick())
}

// due tells whether it is time, which was set to be within that long. If it is
// further away, the clock went back.
func due(now, at time.Time, within time.Duration) bool {
	return !now.Before(at) || at.Sub(now) > within
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return tickMsg{} })
}

// load reads the state again, one reading at a time.
func (m *model) load() tea.Cmd {
	if m.loading {
		m.reload = true
		return nil
	}
	m.loading, m.loadedAt = true, m.opts.now()
	return func() tea.Msg {
		providers, err := m.opts.Load(m.ctx)
		return loadedMsg{providers, err}
	}
}

// refresh starts reading the providers, unless it is already being done.
func (m *model) refresh(auto bool) tea.Cmd {
	if m.refreshing {
		return nil
	}
	m.refreshing, m.asked = true, !auto
	if !auto {
		m.note = ""
	}
	done := make(chan refreshedMsg, 1)
	// Started here and not in the command, which might never run: Run waits
	// for all that was started.
	m.jobs.Go(func() {
		msg := refreshedMsg{asked: !auto}
		defer func() {
			if p := recover(); p != nil {
				msg.panicked = fmt.Sprintf("%v\n%s", p, debug.Stack())
			}
			done <- msg
		}()
		msg.note, msg.err = m.opts.Refresh(m.ctx, auto)
	})
	return func() tea.Msg {
		msg := <-done
		// In a command, Bubble Tea restores the terminal.
		if msg.panicked != "" {
			panic(msg.panicked)
		}
		return msg
	}
}

// Update implements tea.Model.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		return m, m.key(msg.String())
	case tea.ColorProfileMsg:
		m.profile = msg.Profile
	case tickMsg:
		now := m.opts.now()
		var load, refresh tea.Cmd
		if due(now, m.loadedAt.Add(loadEvery), loadEvery) {
			load = m.load()
		}
		if due(now, m.nextRefresh, refreshEvery) {
			refresh = m.refresh(true)
		}
		return m, tea.Batch(load, refresh, tick())
	case loadedMsg:
		m.loading = false
		m.loadErr = msg.err
		// They are there even if only their history could not be read.
		if msg.err == nil || msg.providers != nil {
			m.providers, m.loaded = order(msg.providers), true
			m.ranks = ranks(msg.providers)
			m.reselect()
		}
		if m.reload {
			m.reload = false
			return m, m.load()
		}
	case refreshedMsg:
		now := m.opts.now()
		m.refreshing, m.refreshErr, m.refreshedAt = false, msg.err, now
		m.nextRefresh = now.Add(refreshEvery)
		if msg.asked {
			m.askedUntil = now.Add(askAgain)
			m.tell(msg.note, colored(warnRole))
		}
		if m.again {
			m.again = false
			return m, tea.Batch(m.load(), m.refresh(false))
		}
		return m, m.load()
	}
	return m, nil
}

func (m *model) key(key string) tea.Cmd {
	switch key {
	case "q", "ctrl+c":
		return tea.Quit
	case "r":
		switch {
		case m.refreshing:
			// An automatic one does not read everything.
			m.again = !m.asked
		case due(m.opts.now(), m.askedUntil, askAgain):
			return m.refresh(false)
		}
	case "?":
		if m.screen == helpScreen {
			m.screen, m.scroll = listScreen, 0
		} else {
			m.screen, m.scroll = helpScreen, 0
		}
	case "esc":
		m.screen, m.scroll = listScreen, 0
	case "enter":
		if m.screen == listScreen && len(m.providers) > 0 {
			m.screen, m.scroll = detailScreen, 0
		}
	case "t":
		m.nextTheme(1)
	case "T":
		m.nextTheme(-1)
	case "b":
		m.toggleBackground()
	case "tab":
		m.period = (m.period + 1) % len(status.Periods)
	case "1", "2", "3":
		m.period = int(key[0] - '1')
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	}
	return nil
}

// move goes to the provider above or below, or scrolls the other screens.
func (m *model) move(by int) {
	if m.screen != listScreen {
		m.scroll = max(m.scroll+by, 0) // the view knows where it ends
		return
	}
	if len(m.providers) > 0 {
		m.cursor = min(max(m.cursor+by, 0), len(m.providers)-1)
		m.selected = m.providers[m.cursor].ID
	}
}

// reselect finds the selected provider again after a load.
func (m *model) reselect() {
	i := slices.IndexFunc(m.providers, func(p status.Provider) bool { return p.ID == m.selected })
	if i < 0 {
		// The details of another provider would be a surprise.
		if m.screen == detailScreen {
			m.screen, m.scroll = listScreen, 0
		}
		if len(m.providers) == 0 {
			return
		}
		i = min(m.cursor, len(m.providers)-1)
	}
	m.cursor, m.selected = i, m.providers[i].ID
}

// The groups of the list, in their order.
const (
	subscriptionOnly = iota
	subscriptionAndPayg
	paygOnly
	noData
)

func group(p status.Provider) int {
	sub := len(p.Quotas) > 0 || p.Subscription != nil && p.Subscription.State == provider.SubActive
	payg := len(p.Balances) > 0 || len(p.Spend) > 0
	switch {
	case sub && payg:
		return subscriptionAndPayg
	case sub:
		return subscriptionOnly
	case payg:
		return paygOnly
	}
	return noData
}

// order puts the providers in groups by how they are paid for now.
func order(providers []status.Provider) []status.Provider {
	ordered := slices.Clone(providers)
	slices.SortStableFunc(ordered, func(a, b status.Provider) int { return cmp.Compare(group(a), group(b)) })
	return ordered
}

package collect

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/apitest"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// auto runs a collect that nobody asked for, and tells which providers it
// tried and how many times it ran Claude Code.
func auto(t *testing.T, st *store.Store, answers map[string]apitest.Reply, at time.Time) (tried string, claudeRuns int) {
	t.Helper()
	var out strings.Builder
	_, err := Run(t.Context(), &out, withClaude, st, Options{
		Auto:      true,
		Transport: apitest.New(t, answers),
		Getenv:    func(name string) string { return keys[name] },
		Now:       func() time.Time { return at },
		Usage: func(context.Context) ([]byte, error) {
			claudeRuns++
			return says("1", "2", "0"), nil
		},
		NotAsked: func(line string) { t.Errorf("not asked: %s", line) },
	})
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(out.String()) {
		if name, _, found := strings.Cut(line, ":"); found && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "Nothing") {
			tried += name + " "
		}
	}
	return strings.TrimSpace(tried), claudeRuns
}

func TestAnAutomaticRunNeverRunsUsage(t *testing.T) {
	st := open(t)
	// Nothing was ever read: a run that was asked for would run it.
	for _, at := range []time.Time{start, start.Add(2 * time.Hour), start.Add(30 * 24 * time.Hour)} {
		if _, runs := auto(t, st, map[string]apitest.Reply{deepSeekURL: deepSeekBalance("1.00")}, at); runs != 0 {
			t.Errorf("at %v: Claude Code ran %d times", at, runs)
		}
	}
	view, err := st.Latest(t.Context(), "claude", start)
	if err != nil || len(view.Reads) != 0 {
		t.Errorf("reads of Claude Code: %v, %v", view.Reads, err)
	}
}

func TestAnAutomaticRunLeavesAloneWhatWasTried(t *testing.T) {
	for _, c := range []struct {
		status int
		pause  time.Duration
	}{
		{200, autoEvery},
		{500, autoEvery},
		{401, refusedPause},
		{403, refusedPause},
		{429, refusedPause},
	} {
		st := open(t)
		answers := map[string]apitest.Reply{deepSeekURL: deepSeekBalance("1.00")}
		if c.status != 200 {
			answers[deepSeekURL] = apitest.Reply{Status: c.status}
		}
		for _, step := range []struct {
			after time.Duration
			want  string
		}{{0, "DeepSeek"}, {time.Minute, ""}, {c.pause - time.Second, ""}, {c.pause, "DeepSeek"}} {
			if got, _ := auto(t, st, answers, start.Add(step.after)); got != step.want {
				t.Errorf("status %d, after %v: tried %q, want %q", c.status, step.after, got, step.want)
			}
		}
		// A run that was asked for tries it anyway.
		at := start.Add(c.pause + time.Second)
		if out, _ := run(t, withClaude, st, apitest.New(t, answers), at); !strings.Contains(out, "DeepSeek:") {
			t.Errorf("status %d: a run that was asked for did not try: %q", c.status, out)
		}
	}
}

// A key that is not valid, or that cannot read one thing, waits alone: the rest
// is still read.
func TestAnAutomaticRunLeavesOutOnlyWhatWasDenied(t *testing.T) {
	const badKey = usageURL + " Bearer test-coding-key"
	only := func(id string) config.Config {
		return config.Config{Providers: slices.DeleteFunc(slices.Clone(settings.Providers), func(p config.Provider) bool { return p.ID != id })}
	}
	read := func(source, label string) string { return source + "/" + label }
	for _, c := range []struct {
		name, id string
		refused  map[string]int
		waits    []string // the reads that wait for an hour
		others   []string // the reads that do not
	}{
		{"a key", "nanogpt",
			map[string]int{badKey: 401, balanceURL + " test-coding-key": 401, nanoSubURL + " Bearer test-coding-key": 401},
			[]string{read("spend", "coding")},
			[]string{read("balance", ""), read("subscription", ""), read("spend", "chat")}},
		{"the balance", "nanogpt", map[string]int{balanceURL: 403},
			[]string{read("balance", "")},
			[]string{read("subscription", ""), read("spend", "chat"), read("spend", "coding")}},
		{"the plan", "mistral", map[string]int{subscriptionURL: 403},
			[]string{read("subscription", "")}, []string{read("quota", "")}},
		{"everything", "mistral", map[string]int{subscriptionURL: 403, budgetURL: 401},
			[]string{read("subscription", ""), read("quota", "")}, nil},
		// Too many requests are about all of them.
		{"too many", "nanogpt", map[string]int{badKey: 429},
			[]string{read("balance", ""), read("subscription", ""), read("spend", "chat"), read("spend", "coding")}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			st, cfg := open(t), only(c.id)
			answers := replies()
			for request, code := range c.refused {
				answers[request] = apitest.Reply{Status: code}
			}
			tried := map[string]time.Time{}
			for _, after := range []time.Duration{0, autoEvery, 2 * autoEvery, refusedPause, refusedPause + autoEvery} {
				now := start.Add(after)
				_, err := Run(t.Context(), io.Discard, cfg, st, Options{
					Auto:      true,
					Transport: apitest.New(t, answers),
					Getenv: func(name string) string {
						if len(c.others) == 0 && after%refusedPause != 0 {
							t.Errorf("after %v: asked for %s", after, name)
						}
						return keys[name]
					},
					Now: func() time.Time { return now },
				})
				if err != nil {
					t.Fatal(err)
				}
				view, err := st.Latest(t.Context(), c.id, now)
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range view.Reads {
					tried[read(r.Source, r.Label)] = r.TriedAt
				}
				for _, name := range c.others {
					if !tried[name].Equal(now) {
						t.Errorf("after %v: %s was last tried at %v", after, name, tried[name])
					}
				}
				for _, name := range c.waits {
					if want := start.Add(after.Truncate(refusedPause)); !tried[name].Equal(want) {
						t.Errorf("after %v: %s was last tried at %v, want %v", after, name, tried[name], want)
					}
				}
			}
			// A run that was asked for tries everything.
			now := start.Add(refusedPause + autoEvery + time.Minute)
			run(t, cfg, st, apitest.New(t, answers), now)
			view, err := st.Latest(t.Context(), c.id, now)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range view.Reads {
				if !r.TriedAt.Equal(now) {
					t.Errorf("asked for: %s was last tried at %v", read(r.Source, r.Label), r.TriedAt)
				}
			}
		})
	}
}

// What was never read does not wait for what was denied: a key that is new in
// the configuration, or what a run that was stopped did not get to.
func TestAnAutomaticRunTriesWhatWasNeverRead(t *testing.T) {
	st := open(t)
	cfg := config.Config{Providers: slices.Clone(settings.Providers[:1])}
	cfg.Providers[0].Keys = settings.Providers[0].Keys[:1]
	denied := map[string]apitest.Reply{balanceURL: {Status: 401}, nanoSubURL: {Status: 401}, usageURL: {Status: 401}}
	run(t, cfg, st, apitest.New(t, denied), start)

	cfg.Providers[0].Keys = settings.Providers[0].Keys
	_, err := Run(t.Context(), io.Discard, cfg, st, Options{
		Auto:      true,
		Transport: apitest.New(t, map[string]apitest.Reply{usageURL + " Bearer test-chat-key": usage("2", "")}),
		Getenv:    func(name string) string { return keys[name] },
		Now:       func() time.Time { return start.Add(autoEvery) },
	})
	if err != nil {
		t.Fatal(err)
	}
	view, err := st.Latest(t.Context(), "nanogpt", start.Add(autoEvery))
	if err != nil || len(view.Keys) != 1 || view.Keys[0].Label != "chat" {
		t.Errorf("keys: %+v, %v", view.Keys, err)
	}

	// Mistral, whose first run was stopped after the plan was denied.
	refusal := provider.Read{Source: provider.SourceSubscription, At: start, Problem: "access denied"}
	if err := st.Save(t.Context(), "mistral", refusal); err != nil {
		t.Fatal(err)
	}
	cfg = config.Config{Providers: settings.Providers[2:]}
	_, err = Run(t.Context(), io.Discard, cfg, st, Options{
		Auto:      true,
		Transport: apitest.New(t, map[string]apitest.Reply{budgetURL: replies()[budgetURL]}),
		Getenv:    func(name string) string { return keys[name] },
		Now:       func() time.Time { return start.Add(autoEvery) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if view, err := st.Latest(t.Context(), "mistral", start.Add(autoEvery)); err != nil || len(view.Quotas) != 2 {
		t.Errorf("quotas: %+v, %v", view.Quotas, err)
	}
}

// What was read with a key that is no longer in the configuration does not count
// as something else to read.
func TestAnAutomaticRunWhenAllTheKeysLeftAreDenied(t *testing.T) {
	st := open(t)
	cfg := config.Config{Providers: []config.Provider{settings.Providers[0]}}
	run(t, cfg, st, apitest.New(t, replies()), start.Add(-time.Hour))
	cfg.Providers = slices.Clone(cfg.Providers)
	cfg.Providers[0].Keys = cfg.Providers[0].Keys[1:]
	denied := map[string]apitest.Reply{balanceURL: {Status: 401}, nanoSubURL: {Status: 401}, usageURL: {Status: 401}}
	run(t, cfg, st, apitest.New(t, denied), start)

	_, err := Run(t.Context(), io.Discard, cfg, st, Options{
		Auto:      true,
		Transport: apitest.New(t, nil),
		Getenv: func(name string) string {
			t.Errorf("asked for %s", name)
			return ""
		},
		Now: func() time.Time { return start.Add(autoEvery) },
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The key of a provider that is left alone is not asked for: that can ask for a
// password.
func TestAnAutomaticRunDoesNotAskForTheKeysItDoesNotUse(t *testing.T) {
	st := open(t)
	auto(t, st, map[string]apitest.Reply{deepSeekURL: deepSeekBalance("1.00")}, start)
	_, err := Run(t.Context(), io.Discard, withClaude, st, Options{
		Auto:      true,
		Transport: apitest.New(t, nil),
		Getenv: func(name string) string {
			t.Errorf("asked for %s", name)
			return ""
		},
		Now: func() time.Time { return start.Add(time.Minute) },
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheReasonForNotAskingClaudeIsPassedOn(t *testing.T) {
	var got string
	_, err := Run(t.Context(), io.Discard, claudeOnly, open(t), Options{
		Getenv:   func(string) string { return "1" },
		Now:      func() time.Time { return start },
		NotAsked: func(line string) { got = line },
	})
	if want := "Claude Code: not asked: this runs inside Claude Code, where the status line gives the limits"; err != nil || got != want {
		t.Errorf("%q, %v", got, err)
	}
}

// What fails because we are stopped says nothing about the providers.
func TestStoppingSavesNoFailure(t *testing.T) {
	for _, c := range []struct {
		cost    string
		err     error
		problem string // of the attempt, after the stop
	}{
		{"0", runFinished, provider.ProblemUnfinished},
		{"0.5", runFinished, provider.ProblemCost},
		{"null", nil, provider.ProblemCostUnknown},
	} {
		st := open(t)
		ctx, stop := context.WithCancel(t.Context())
		_, err := Run(ctx, io.Discard, withClaude, st, Options{
			// Waits for the stop, as a request that gets no answer.
			Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}),
			Getenv: func(name string) string { return keys[name] },
			Now:    func() time.Time { return start },
			Usage: func(context.Context) ([]byte, error) {
				stop()
				return says("1", "2", c.cost), c.err
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		deepSeek, err := st.Latest(t.Context(), "deepseek", start)
		if err != nil || len(deepSeek.Reads) != 1 || deepSeek.Reads[0].Source != provider.SourceRefresh {
			t.Errorf("reads of DeepSeek: %v, %v", deepSeek.Reads, err)
		}
		claude, err := st.Latest(t.Context(), "claude", start)
		if err != nil || len(claude.Reads) != 1 || claude.Reads[0].Problem != c.problem {
			t.Errorf("cost %s: reads of Claude Code: %v, %v", c.cost, claude.Reads, err)
		}
	}
}

// Also from the goroutines of an adapter, so that the dashboard can restore the
// terminal.
func TestAPanicWhileReadingReachesTheCaller(t *testing.T) {
	for _, p := range settings.Providers {
		func() {
			defer func() {
				if got, _ := recover().(string); !strings.Contains(got, "made-up panic") {
					t.Errorf("%s: recovered %q", p.ID, got)
				}
			}()
			Run(t.Context(), io.Discard, config.Config{Providers: []config.Provider{p}}, open(t), Options{
				Transport: roundTrip(func(*http.Request) (*http.Response, error) { panic("made-up panic") }),
				Getenv:    func(name string) string { return keys[name] },
				Now:       func() time.Time { return start },
			})
			t.Errorf("%s: no panic", p.ID)
		}()
	}
}

// Two dashboards that open together, or one that is closed before the answer,
// do not ask twice. That is so also after a run that was asked for.
func TestARunIsSavedBeforeItAsks(t *testing.T) {
	for _, auto := range []bool{true, false} {
		testSavedBeforeItAsks(t, auto)
	}
}

func testSavedBeforeItAsks(t *testing.T, first bool) {
	st := open(t)
	cfg := config.Config{Providers: slices.DeleteFunc(slices.Clone(withClaude.Providers), func(p config.Provider) bool { return p.ID == "claude" })}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	requests := 0
	for _, automatic := range []bool{first, true} {
		_, err := Run(ctx, io.Discard, cfg, st, Options{
			Auto: automatic,
			Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				stop()
				<-r.Context().Done()
				return nil, r.Context().Err()
			}),
			Getenv: func(name string) string { return keys[name] },
			Now:    func() time.Time { return start },
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx = t.Context()
	}
	if requests != 1 {
		t.Errorf("%d requests", requests)
	}
	// That is not something to tell the user.
	if text := show(t, cfg, st, start); strings.Contains(text, "refresh") || strings.Contains(text, "!") {
		t.Errorf("status: %s", text)
	}
	if tried, _ := auto(t, st, map[string]apitest.Reply{deepSeekURL: deepSeekBalance("1.00")}, start.Add(autoEvery)); tried != "DeepSeek" {
		t.Errorf("later: tried %q", tried)
	}
}

// After the clock went back, what was tried "later" does not count.
func TestAnAutomaticRunAfterTheClockWentBack(t *testing.T) {
	st := open(t)
	answers := map[string]apitest.Reply{deepSeekURL: deepSeekBalance("1.00")}
	auto(t, st, answers, start.Add(24*time.Hour))
	for _, step := range []struct {
		after time.Duration
		want  string
	}{{0, "DeepSeek"}, {time.Minute, ""}, {autoEvery, "DeepSeek"}} {
		if got, _ := auto(t, st, answers, start.Add(step.after)); got != step.want {
			t.Errorf("after %v: tried %q, want %q", step.after, got, step.want)
		}
	}
}

// A refusal that had already arrived when we were stopped counts.
func TestStoppingSavesARefusal(t *testing.T) {
	st := open(t)
	ctx, stop := context.WithCancel(t.Context())
	refused := apitest.New(t, map[string]apitest.Reply{deepSeekURL: {Status: 429}})
	_, err := Run(ctx, io.Discard, withClaude, st, Options{
		Auto: true,
		Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			defer stop()
			return refused.RoundTrip(r)
		}),
		Getenv: func(name string) string { return keys[name] },
		Now:    func() time.Time { return start },
	})
	if err != nil {
		t.Fatal(err)
	}
	if tried, _ := auto(t, st, nil, start.Add(refusedPause-time.Second)); tried != "" {
		t.Errorf("tried %q", tried)
	}
}

// Without a file, a key that is not set yet leaves no trace: the provider is
// tried as soon as it is.
func TestAnAutomaticRunWithoutAFile(t *testing.T) {
	st := open(t)
	cfg := withClaude
	cfg.Default = true
	answers := map[string]apitest.Reply{deepSeekURL: deepSeekBalance("1.00")}
	for _, c := range []struct {
		getenv func(string) string
		want   int
	}{
		{func(string) string { return "" }, 0},
		{func(name string) string { return keys[name] }, 1},
	} {
		requests := 0
		_, err := Run(t.Context(), io.Discard, cfg, st, Options{
			Auto: true,
			Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				return apitest.New(t, answers).RoundTrip(r)
			}),
			Getenv: c.getenv,
			Now:    func() time.Time { return start },
		})
		if err != nil || requests != c.want {
			t.Errorf("%d requests, want %d, %v", requests, c.want, err)
		}
	}
}

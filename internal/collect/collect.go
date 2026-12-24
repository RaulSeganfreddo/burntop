// Package collect reads every provider that is on and saves what it finds.
package collect

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/api"
	"github.com/RaulSeganfreddo/burntop/internal/claude"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// Options replaces the outside world in tests. The zero value uses the real one.
type Options struct {
	Transport http.RoundTripper
	Getenv    func(string) string
	Now       func() time.Time
	Usage     func(context.Context) ([]byte, error) // runs /usage of Claude Code

	// Auto is for a run that nobody asked for just now: it never runs /usage,
	// and leaves alone what was tried recently or said no.
	Auto bool
	// NoTerminal is for when the terminal shows a screen: the key commands
	// cannot ask for anything there, and are stopped as a whole.
	NoTerminal bool
	// NotAsked, if set, gets the line that says why Claude Code was not run.
	NotAsked func(string)
}

// How long an automatic run leaves a provider alone after trying it, and what
// said no after that.
const (
	autoEvery    = 5 * time.Minute
	refusedPause = time.Hour
)

// Run reads every provider that is on, once, and saves each outcome. It writes
// to w one line for each provider and one for each problem, without values. It
// returns false if something could not be read; not asking Claude Code because
// it is too soon is not that. The error is about the database.
//
// If ctx is done while it runs, what failed because of that is not saved: it
// says nothing about the providers.
func Run(ctx context.Context, w io.Writer, cfg config.Config, st *store.Store, opts Options) (bool, error) {
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Usage == nil {
		opts.Usage = claude.RunUsage
	}
	client := api.New(opts.Transport)

	// One provider at a time, so that a locked keyring asks for its password
	// once. The requests start only when all the keys are there.
	var adapters []provider.Provider
	var names []string
	for _, p := range cfg.Providers {
		// Without a key there is nothing to read.
		if !p.Enabled || len(p.Keys) == 0 {
			continue
		}
		// Without a file nobody asked for this provider.
		if cfg.Default && !slices.ContainsFunc(p.Keys, isSet(opts.Getenv)) {
			continue
		}
		// Before getting the keys: that can ask for a password.
		skip := func(source, label string) bool { return false }
		reason, err := st.Claim(ctx, p.ID, started(opts.Now()), func(view store.View) string {
			if !opts.Auto {
				return ""
			}
			var alone bool
			if skip, alone = leftAlone(view, p, opts.Now()); alone {
				return "it was tried recently"
			}
			return ""
		})
		if err != nil {
			return false, err
		}
		if reason != "" {
			continue
		}
		credentials := p.Credentials(ctx, opts.Getenv, opts.NoTerminal)
		adapters = append(adapters, provider.New(p.ID, client, credentials, opts.Now, skip))
		names = append(names, p.Name)
	}
	// Claude Code takes no key: its limits come from running it. It is last, so
	// that it delays none of the others.
	var usage claudeAdapter
	var waiting string
	if !opts.Auto {
		var err error
		if usage, waiting, err = claudeUsage(ctx, cfg, st, opts); err != nil {
			return false, err
		}
	}
	if usage.adapter != nil {
		adapters = append(adapters, usage.adapter)
		names = append(names, usage.name)
	}
	if len(adapters) == 0 && waiting == "" {
		fmt.Fprintln(w, "Nothing to read: no provider with an API key is turned on, or no key is set.")
		return true, nil
	}

	// Also if saving fails, nothing is left running.
	requests, cancel := context.WithCancel(ctx)
	var running sync.WaitGroup
	defer running.Wait()
	defer cancel()
	results := make([]chan outcome, len(adapters))
	for i, a := range adapters {
		results[i] = make(chan outcome, 1)
		running.Go(func() {
			var o outcome
			// A panic is passed on to the caller, which may have a screen to
			// restore.
			defer func() {
				if p := recover(); p != nil {
					o.panicked = fmt.Sprintf("%v\n%s", p, debug.Stack())
				}
				results[i] <- o
			}()
			o.reads = a.Collect(requests)
			// At once: we can be stopped while others are still running.
			for _, read := range o.reads {
				if ctx.Err() != nil && !provider.Final(read.Problem) {
					continue
				}
				if o.err = st.Save(context.WithoutCancel(ctx), a.ID(), read); o.err != nil {
					break
				}
			}
		})
	}

	ok := true
	for i := range adapters {
		o := <-results[i]
		if o.panicked != "" {
			panic(o.panicked)
		}
		if o.err != nil {
			return false, o.err
		}
		var problems []string
		for _, read := range o.reads {
			if read.Problem != "" {
				problems = append(problems, provider.Describe(read.Source, read.Label)+": "+read.Problem)
			}
		}
		if len(problems) == 0 {
			fmt.Fprintf(w, "%s: ok\n", names[i])
			continue
		}
		ok = false
		fmt.Fprintf(w, "%s:\n", names[i])
		for _, problem := range problems {
			fmt.Fprintf(w, "  %s\n", problem)
		}
	}
	if waiting != "" {
		fmt.Fprintln(w, waiting)
		if opts.NotAsked != nil {
			opts.NotAsked(waiting)
		}
	}
	return ok, nil
}

// started is what is saved before a provider is tried, so that the automatic
// runs of two dashboards or of a timer do not add up, also if one is stopped
// early.
func started(now time.Time) provider.Read {
	return provider.Read{Source: provider.SourceRefresh, At: now, Problem: provider.ProblemUnfinished}
}

// leftAlone tells, from what is stored, whether an automatic run does not try
// the provider now. If it does, skip tells which sources it still leaves out:
// those that were denied access. A key that is not valid, or that cannot read
// one thing, does not stop the rest.
func leftAlone(view store.View, p config.Provider, now time.Time) (skip func(source, label string) bool, alone bool) {
	var denied []store.ReadStatus
	for _, r := range view.Reads {
		age := now.Sub(r.TriedAt)
		switch {
		case age < 0:
			// From before the clock went back.
		case age < autoEvery:
			return nil, true
		case age >= refusedPause:
		case provider.Denied(r.Problem):
			denied = append(denied, r)
		case provider.Refused(r.Problem):
			// Too many requests: whatever they were for, there must be fewer.
			return nil, true
		}
	}
	skip = func(source, label string) bool {
		return slices.ContainsFunc(denied, func(r store.ReadStatus) bool { return r.Source == source && r.Label == label })
	}
	labels := make([]string, len(p.Keys))
	for i, k := range p.Keys {
		labels[i] = k.Label
	}
	left := slices.ContainsFunc(provider.Planned(p.ID, labels), func(r provider.Read) bool { return !skip(r.Source, r.Label) })
	return skip, !left
}

// outcome is what one provider gave, and whether it was saved.
type outcome struct {
	reads    []provider.Read
	err      error
	panicked string
}

type claudeAdapter struct {
	adapter provider.Provider // nil if Claude Code is not to be run now
	name    string
}

// claudeUsage returns what asks Claude Code for its limits, or the line that
// says why it does not now. It returns neither if nobody asked for it: without a
// configuration file, or turned off there.
func claudeUsage(ctx context.Context, cfg config.Config, st *store.Store, opts Options) (claudeAdapter, string, error) {
	none := claudeAdapter{}
	usage := claude.Usage{Run: opts.Usage}
	i := slices.IndexFunc(cfg.Providers, func(p config.Provider) bool { return p.ID == usage.ID() })
	if cfg.Default || i < 0 || !cfg.Providers[i].Enabled || cfg.Providers[i].NoUsageCommand {
		return none, "", nil
	}
	name := cfg.Providers[i].Name
	usage.At = opts.Now()
	inside := opts.Getenv("CLAUDECODE") != ""
	reason, err := st.Claim(ctx, usage.ID(), usage.Started(), func(view store.View) string {
		return claude.Wait(view, usage.At, inside)
	})
	if err != nil {
		return none, "", err
	}
	if reason != "" {
		return none, fmt.Sprintf("%s: not asked: %s", name, reason), nil
	}
	return claudeAdapter{usage, name}, "", nil
}

func isSet(getenv func(string) string) func(config.Key) bool {
	return func(k config.Key) bool { return strings.TrimSpace(getenv(k.Env)) != "" }
}

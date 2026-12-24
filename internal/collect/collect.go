// Package collect reads every provider that is on and saves what it finds.
package collect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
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
}

// Run reads every provider that is on, once, and saves each outcome. It writes
// to w one line for each provider and one for each problem, without values. It
// returns false if something could not be read; not asking Claude Code because
// it is too soon is not that. The error is about the database.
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
		credentials := p.Credentials(ctx, opts.Getenv)
		// Without a file nobody asked for this provider.
		if cfg.Default && !slices.ContainsFunc(credentials, wanted) {
			continue
		}
		adapters = append(adapters, provider.New(p.ID, client, credentials, opts.Now))
		names = append(names, p.Name)
	}
	// Claude Code takes no key: its limits come from running it. It is last, so
	// that it delays none of the others.
	usage, waiting, err := claudeUsage(ctx, cfg, st, opts)
	if err != nil {
		return false, err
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
			o := outcome{reads: a.Collect(requests)}
			// At once: we can be stopped while others are still running.
			for _, read := range o.reads {
				if o.err = st.Save(context.WithoutCancel(ctx), a.ID(), read); o.err != nil {
					break
				}
			}
			results[i] <- o
		})
	}

	ok := true
	for i := range adapters {
		o := <-results[i]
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
	}
	return ok, nil
}

// outcome is what one provider gave, and whether it was saved.
type outcome struct {
	reads []provider.Read
	err   error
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

func wanted(c config.Credential) bool { return !errors.Is(c.Err, config.ErrNotSet) }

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
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/api"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// Options replaces the outside world in tests. The zero value uses the real one.
type Options struct {
	Transport http.RoundTripper
	Getenv    func(string) string
	Now       func() time.Time
}

// Run reads every provider that is on, once, and saves each outcome. It writes
// to w one line for each provider and one for each problem, without values. It
// returns false if something could not be read. The error is about saving.
func Run(ctx context.Context, w io.Writer, cfg config.Config, st *store.Store, opts Options) (bool, error) {
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Now == nil {
		opts.Now = time.Now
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
	if len(adapters) == 0 {
		fmt.Fprintln(w, "Nothing to read: no provider with an API key is turned on, or no key is set.")
		return true, nil
	}

	results := make([]chan []provider.Read, len(adapters))
	for i, a := range adapters {
		results[i] = make(chan []provider.Read, 1)
		go func() { results[i] <- a.Collect(ctx) }()
	}

	ok := true
	for i, a := range adapters {
		var problems []string
		for _, read := range <-results[i] {
			if err := st.Save(ctx, a.ID(), read); err != nil {
				return false, err
			}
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
	return ok, nil
}

func wanted(c config.Credential) bool { return !errors.Is(c.Err, config.ErrNotSet) }

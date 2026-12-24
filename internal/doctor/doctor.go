// Package doctor tries every remote source and reports how it answers: HTTP
// status, field names and types. It never prints keys or values.
package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/api"
	"github.com/RaulSeganfreddo/burntop/internal/config"
)

// Options replaces the outside world in tests. The zero value uses the real one.
type Options struct {
	Transport http.RoundTripper
	Getenv    func(string) string
	Now       func() time.Time
}

// result is the outcome of one request.
type result struct {
	ok    bool
	lines []string
}

// keyRun is what happened with one key of a provider.
type keyRun struct {
	config.Credential
	results []result // one per source, if there is a key
}

// Run tries every source of the providers that are on, once for each of their
// keys, and writes the report to w. It returns false if a key named in the
// configuration could not be read, or if a source that was tried did not
// answer with HTTP 200 and JSON.
func Run(ctx context.Context, w io.Writer, cfg config.Config, opts Options) bool {
	if opts.Getenv == nil {
		opts.Getenv = os.Getenv
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	client := api.New(opts.Transport)

	fmt.Fprintln(w, "Status, field names and types only. Keys and values are never shown.")
	fmt.Fprintln(w, "Before sharing this report, check the key labels, the variable names\nand the fields marked \"not documented\".")

	// One key at a time, so that a locked keyring asks for its password once.
	list := providers(opts.Now())
	runs := make([][]keyRun, len(list))
	for i, p := range list {
		for _, c := range settingsOf(cfg, p.id).Credentials(ctx, opts.Getenv, false) {
			runs[i] = append(runs[i], keyRun{Credential: c})
		}
	}

	var wg sync.WaitGroup
	for i, p := range list {
		for n := range runs[i] {
			run := &runs[i][n]
			if run.Err != nil {
				continue
			}
			run.results = make([]result, len(p.sources))
			for j, src := range p.sources {
				wg.Go(func() { run.results[j] = try(ctx, client, src, run.Key) })
			}
		}
	}
	wg.Wait()

	ok := true
	for i, p := range list {
		if len(runs[i]) == 0 {
			fmt.Fprintf(w, "\n%s\n  skipped: not turned on in the configuration\n", p.name)
			continue
		}
		for n, run := range runs[i] {
			heading := p.name
			if run.Label != "" {
				heading += fmt.Sprintf(", key %q", run.Label)
			}
			fmt.Fprintf(w, "\n%s\n", heading)
			if run.Err != nil {
				fmt.Fprintf(w, "  skipped: %v\n", run.Err)
				// Without a file nobody asked for this provider, so having
				// no key for it is fine.
				ok = ok && cfg.Default && errors.Is(run.Err, config.ErrNotSet)
				continue
			}
			for j, src := range p.sources {
				fmt.Fprintf(w, "  %s: %s %s\n", src.name, src.method, src.url)
				res := run.results[j]
				lines := res.lines
				if label, found := sameAnswer(runs[i][:n], j, res); found {
					lines = []string{lines[0], fmt.Sprintf("same fields as with key %q", label)}
				}
				for _, line := range lines {
					fmt.Fprintf(w, "    %s\n", line)
				}
				ok = ok && res.ok
			}
		}
	}
	return ok
}

// settingsOf returns the settings of a provider, without keys if it is off.
func settingsOf(cfg config.Config, id string) config.Provider {
	for _, p := range cfg.Providers {
		if p.ID == id && p.Enabled {
			return p
		}
	}
	return config.Provider{}
}

// sameAnswer looks for an earlier key that got the same successful answer from
// source j, and returns its label.
func sameAnswer(earlier []keyRun, j int, res result) (string, bool) {
	if !res.ok {
		return "", false
	}
	for _, run := range earlier {
		if run.results != nil && run.results[j].ok && slices.Equal(run.results[j].lines, res.lines) {
			return run.Label, true
		}
	}
	return "", false
}

func try(ctx context.Context, client *api.Client, src source, key string) result {
	header := http.Header{}
	src.auth(header, key)

	status, body, err := client.Do(ctx, src.method, src.url, src.query, header)
	switch {
	case errors.Is(err, api.ErrInvalidRequest):
		return result{lines: []string{err.Error()}}
	case status == 0:
		return result{lines: []string{"no answer: " + err.Error()}}
	}

	success := status == http.StatusOK
	lines := []string{describeStatus(status)}
	switch {
	case errors.Is(err, api.ErrTooLarge):
		return result{lines: append(lines, "body too large, ignored")}
	case err != nil:
		return result{lines: append(lines, "body not read: "+err.Error())}
	case len(bytes.TrimSpace(body)) == 0:
		return result{lines: append(lines, "empty body")}
	}

	value, err := decode(body)
	if err != nil {
		// DetectContentType returns one of a fixed set of names, so this
		// shows nothing of the body.
		return result{lines: append(lines, "body is not JSON, looks like "+http.DetectContentType(body))}
	}
	s := newShape(src.fields, src.enums)
	s.add(value)
	return result{ok: success, lines: append(lines, s.lines(success)...)}
}

func decode(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data")
	}
	return value, nil
}

func describeStatus(code int) string {
	text := fmt.Sprintf("HTTP %d %s", code, http.StatusText(code))
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return text + ": access denied"
	case code == http.StatusTooManyRequests:
		return text + ": try again later"
	case code >= 300 && code < 400:
		return text + ": redirect not followed"
	}
	return text
}

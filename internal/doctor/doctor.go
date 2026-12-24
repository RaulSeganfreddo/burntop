// Package doctor tries every remote source and reports how it answers: HTTP
// status, field names and types. It never prints keys or values.
package doctor

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/config"
)

const (
	requestTimeout = 10 * time.Second
	maxBody        = 4 << 20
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
	label   string
	key     string
	err     error    // why there is no key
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
	client := &http.Client{
		Transport: opts.Transport,
		// A redirect could carry the key to another host: report it instead.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	fmt.Fprintln(w, "Status, field names and types only. Keys and values are never shown.")
	fmt.Fprintln(w, "Before sharing this report, check the key labels, the variable names\nand the fields marked \"not documented\".")

	// One key at a time, so that a locked keyring asks for its password once.
	list := providers(opts.Now())
	runs := make([][]keyRun, len(list))
	for i, p := range list {
		for _, k := range keysOf(cfg, p.id) {
			key, err := k.Get(ctx, opts.Getenv)
			runs[i] = append(runs[i], keyRun{label: k.Label, key: key, err: err})
		}
	}

	var wg sync.WaitGroup
	for i, p := range list {
		for n := range runs[i] {
			run := &runs[i][n]
			if run.err != nil {
				continue
			}
			run.results = make([]result, len(p.sources))
			for j, src := range p.sources {
				wg.Go(func() { run.results[j] = try(ctx, client, src, run.key) })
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
			if run.label != "" {
				heading += fmt.Sprintf(", key %q", run.label)
			}
			fmt.Fprintf(w, "\n%s\n", heading)
			if run.err != nil {
				fmt.Fprintf(w, "  skipped: %v\n", run.err)
				// Without a file nobody asked for this provider, so having
				// no key for it is fine.
				ok = ok && cfg.Default && errors.Is(run.err, config.ErrNotSet)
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

// keysOf returns the keys of a provider, or nothing if it is off.
func keysOf(cfg config.Config, id string) []config.Key {
	for _, p := range cfg.Providers {
		if p.ID == id && p.Enabled {
			return p.Keys
		}
	}
	return nil
}

// sameAnswer looks for an earlier key that got the same successful answer from
// source j, and returns its label.
func sameAnswer(earlier []keyRun, j int, res result) (string, bool) {
	if !res.ok {
		return "", false
	}
	for _, run := range earlier {
		if run.results != nil && run.results[j].ok && slices.Equal(run.results[j].lines, res.lines) {
			return run.label, true
		}
	}
	return "", false
}

func try(ctx context.Context, client *http.Client, src source, key string) result {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, src.method, src.url, nil)
	if err != nil {
		return result{lines: []string{"invalid request"}}
	}
	req.URL.RawQuery = src.query.Encode()
	req.Header.Set("Accept", "application/json")
	src.auth(req.Header, key)

	resp, err := client.Do(req)
	if err != nil {
		return result{lines: []string{"no answer: " + describeError(err)}}
	}
	defer resp.Body.Close()

	success := resp.StatusCode == http.StatusOK
	lines := []string{describeStatus(resp.StatusCode)}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	switch {
	case err != nil:
		return result{lines: append(lines, "body not read: "+describeError(err))}
	case len(body) > maxBody:
		return result{lines: append(lines, "body too large, ignored")}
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

// describeError uses fixed messages: the original ones can include local
// addresses, and this report is meant to be shared.
func describeError(err error) string {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.As(err, &dns):
		return "DNS lookup failed"
	case errors.As(err, &cert):
		return "TLS certificate rejected"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	default:
		return "network error"
	}
}

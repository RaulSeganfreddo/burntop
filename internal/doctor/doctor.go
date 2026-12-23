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
	"strings"
	"sync"
	"syscall"
	"time"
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

// Run tries every source whose key is set and writes the report to w. It
// returns false if a source that was tried did not answer with HTTP 200 and JSON.
func Run(ctx context.Context, w io.Writer, opts Options) bool {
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
	fmt.Fprintln(w, "Before sharing this report, check the names marked \"not documented\".")

	list := providers(opts.Now())
	problems := make([]string, len(list))
	results := make([][]result, len(list))
	var wg sync.WaitGroup
	for i, p := range list {
		key := strings.TrimSpace(opts.Getenv(p.keyEnv))
		if problems[i] = keyProblem(key); problems[i] != "" {
			continue
		}
		results[i] = make([]result, len(p.sources))
		for j, src := range p.sources {
			wg.Go(func() { results[i][j] = try(ctx, client, src, key) })
		}
	}
	wg.Wait()

	ok := true
	for i, p := range list {
		fmt.Fprintf(w, "\n%s\n", p.name)
		if problems[i] != "" {
			fmt.Fprintf(w, "  skipped: %s %s\n", p.keyEnv, problems[i])
			continue
		}
		for j, src := range p.sources {
			fmt.Fprintf(w, "  %s: %s %s\n", src.name, src.method, src.url)
			for _, line := range results[i][j].lines {
				fmt.Fprintf(w, "    %s\n", line)
			}
			ok = ok && results[i][j].ok
		}
	}
	return ok
}

func keyProblem(key string) string {
	if key == "" {
		return "is not set"
	}
	for _, c := range []byte(key) {
		if c <= ' ' || c >= 0x7f {
			return "contains characters that cannot be part of a key"
		}
	}
	return ""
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

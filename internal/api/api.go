// Package api sends the requests to the providers. Every request carries a key,
// so this is the one place that decides where a key can go.
package api

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"syscall"
	"time"
)

const (
	requestTimeout = 10 * time.Second
	maxBody        = 4 << 20
)

// Errors of Do that are not about the network.
var (
	ErrInvalidRequest = errors.New("invalid request")
	ErrTooLarge       = errors.New("body too large")
)

// Client sends requests. It can be used by several goroutines at once.
type Client struct {
	http http.Client
}

// New returns a client. A nil transport is the real network; tests give their
// own.
func New(transport http.RoundTripper) *Client {
	return &Client{http: http.Client{
		Transport: transport,
		// A redirect could carry the key to another host: hand it back instead.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// Do sends one request and reads the whole answer. A status of 0 means that
// there was no answer; with a status, an error means that the body could not
// be read. Errors have fixed texts, safe to show and to store.
func (c *Client) Do(ctx context.Context, method, url string, query url.Values, header http.Header) (status int, body []byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return 0, nil, ErrInvalidRequest
	}
	req.URL.RawQuery = query.Encode()
	req.Header.Set("Accept", "application/json")
	maps.Copy(req.Header, header)

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, errors.New(describeError(err))
	}
	defer resp.Body.Close()

	body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	switch {
	case err != nil:
		return resp.StatusCode, nil, errors.New(describeError(err))
	case len(body) > maxBody:
		return resp.StatusCode, nil, ErrTooLarge
	}
	return resp.StatusCode, body, nil
}

// describeError uses fixed messages: the original ones can include local
// addresses, and they are shown in a report that is meant to be shared.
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

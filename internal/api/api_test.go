package api

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"syscall"
	"testing"
)

// All keys and values below are made up.

func TestDescribeErrorHidesTheOriginalMessage(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "timed out"},
		{&net.DNSError{Err: "no such host", Server: "192.0.2.1:53"}, "DNS lookup failed"},
		{&tls.CertificateVerificationError{Err: errors.New("details")}, "TLS certificate rejected"},
		{&net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, "connection refused"},
		{errors.New("details"), "network error"},
	}
	for _, tt := range tests {
		wrapped := &url.Error{Op: "Get", URL: "https://example.com", Err: fmt.Errorf("wrapped: %w", tt.err)}
		if got := describeError(wrapped); got != tt.want {
			t.Errorf("describeError(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestDoSendsTheRequestAndLimitsTheBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/large" {
			io.WriteString(w, strings.Repeat(" ", maxBody+1))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprintf(w, "%s %s %s %s", r.Method, r.URL.RawQuery, r.Header.Get("Accept"), r.Header.Get("X-Api-Key"))
	}))
	defer server.Close()
	client := New(nil)

	header := http.Header{}
	header.Set("x-api-key", "test-key")
	status, body, err := client.Do(t.Context(), http.MethodPost, server.URL, url.Values{"from": {"a b"}}, header)
	if want := "POST from=a+b application/json test-key"; status != http.StatusAccepted || string(body) != want || err != nil {
		t.Errorf("got %d, %q, %v", status, body, err)
	}

	status, body, err = client.Do(t.Context(), http.MethodGet, server.URL+"/large", nil, nil)
	if status != http.StatusOK || body != nil || !errors.Is(err, ErrTooLarge) {
		t.Errorf("large body: got %d, %d bytes, %v", status, len(body), err)
	}

	status, _, err = client.Do(t.Context(), http.MethodGet, "://bad", nil, nil)
	if status != 0 || !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("bad URL: got %d, %v", status, err)
	}
}

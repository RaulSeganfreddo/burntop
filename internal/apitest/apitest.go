// Package apitest stands for the providers in tests, so that they never touch
// the network.
package apitest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

// Reply is the answer to one request.
type Reply struct {
	Status   int
	Body     string
	Location string
}

// Internet sends every request to a local test server that answers by method,
// host and path, and records what it received. It is an http.RoundTripper.
type Internet struct {
	server  *url.URL
	mu      sync.Mutex
	Headers map[string][]http.Header
	Queries map[string]url.Values
}

// New starts the server. A key of replies is "METHOD host/path"; followed by a
// space and the value of the header that carries the API key, it gives that
// key its own answer.
func New(t *testing.T, replies map[string]Reply) *Internet {
	t.Helper()
	f := &Internet{Headers: map[string][]http.Header{}, Queries: map[string]url.Values{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Method + " " + r.Host + r.URL.Path
		f.mu.Lock()
		f.Headers[id] = append(f.Headers[id], r.Header.Clone())
		f.Queries[id] = r.URL.Query()
		f.mu.Unlock()
		answer, ok := replies[id]
		if own, found := replies[id+" "+r.Header.Get("Authorization")+r.Header.Get("X-Api-Key")]; found {
			answer, ok = own, true
		}
		if !ok {
			t.Errorf("unexpected request: %s", id)
			answer.Status = 404
		}
		if answer.Location != "" {
			w.Header().Set("Location", answer.Location)
		}
		w.WriteHeader(answer.Status)
		io.WriteString(w, answer.Body)
	}))
	t.Cleanup(server.Close)
	f.server, _ = url.Parse(server.URL)
	return f
}

// RoundTrip sends the request to the test server instead of its host.
func (f *Internet) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Host = r.URL.Host
	r.URL.Scheme, r.URL.Host = f.server.Scheme, f.server.Host
	return http.DefaultTransport.RoundTrip(r)
}

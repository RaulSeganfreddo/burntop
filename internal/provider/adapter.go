package provider

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/RaulSeganfreddo/burntop/internal/api"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/money"
)

// The fixed texts of Read.Problem. Network errors keep the texts of the client.
const (
	accessDenied     = "access denied"
	tooManyRequests  = "too many requests"
	unexpectedAnswer = "unexpected answer"
	noKey            = "no key"
)

// maxName is how many characters are kept of a name taken from an answer.
const maxName = 100

// What an answer can say at most. Anything above is a mistake, and adding up
// such numbers could overflow and hide the good ones.
const (
	maxAmount  = 1_000_000 * money.Unit
	maxCount   = 1_000_000_000_000
	maxPercent = 100_000
	maxItems   = 16 // quotas or currencies
	maxRows    = 10_000
)

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// New returns the adapter of a provider, or nil if there is none with that ID.
// skip tells which sources not to try, with the label of the key for those that
// are read once per key. now and skip are called by several goroutines at once.
func New(id string, client *api.Client, credentials []config.Credential, now func() time.Time, skip func(source, label string) bool) Provider {
	a := adapter{client: client, credentials: credentials, now: now, skip: skip}
	switch id {
	case "nanogpt":
		return nanoGPT{a}
	case "deepseek":
		return deepSeek{a}
	case "mistral":
		return mistral{a}
	}
	return nil
}

// Planned returns what Collect tries if it skips nothing, for keys with these
// labels: Reads with only their Source and Label.
func Planned(id string, labels []string) []Read {
	switch id {
	case "nanogpt":
		reads := []Read{{Source: SourceBalance}, {Source: SourceSubscription}}
		for _, label := range labels {
			reads = append(reads, Read{Source: SourceSpend, Label: label})
		}
		return reads
	case "deepseek":
		return []Read{{Source: SourceBalance}}
	case "mistral":
		return []Read{{Source: SourceSubscription}, {Source: SourceQuota}}
	}
	return nil
}

// adapter is what every provider needs to read its sources.
type adapter struct {
	client      *api.Client
	credentials []config.Credential
	now         func() time.Time
	skip        func(source, label string) bool
}

// source is one request and how to read its answer.
type source struct {
	name   string // one of the Source constants
	method string
	url    string
	query  url.Values
	header func(key string) http.Header
	// parse puts the data of the body in the Read. It returns false if the
	// body is not what the documentation says.
	parse func(body []byte, r *Read) bool
}

func bearer(key string) http.Header {
	return http.Header{"Authorization": {"Bearer " + key}}
}

// read tries a source with one key.
func (a adapter) read(ctx context.Context, src source, c config.Credential) Read {
	if c.Err != nil {
		return Read{Source: src.name, At: a.now(), Problem: c.Err.Error()}
	}

	status, body, err := a.client.Do(ctx, src.method, src.url, src.query, src.header(c.Key))
	read := Read{Source: src.name, At: a.now()}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		read.Problem = accessDenied
	case status == http.StatusTooManyRequests:
		read.Problem = tooManyRequests
	case status != 0 && status/100 != 2:
		read.Problem = fmt.Sprintf("HTTP %d", status)
	case err != nil:
		read.Problem = err.Error()
	case status != http.StatusOK:
		read.Problem = unexpectedAnswer
	default:
		// Parse into a copy, so that a bad answer leaves no data behind.
		data := read
		if !src.parse(body, &data) {
			read.Problem = unexpectedAnswer
			return read
		}
		return data
	}
	return read
}

// account reads a source that belongs to the account and not to one key: with
// the first usable key, moving on to the next only if access is denied. If no
// key works, the Read has the problem of the last request, or the first one with
// getting a key: it is "access denied" only if that was so with every key. If the
// source is to be skipped, the Read is empty.
func (a adapter) account(ctx context.Context, src source) Read {
	if a.skip(src.name, "") {
		return Read{}
	}
	// A key whose own source is skipped is probably of no use here either.
	var usable, doubtful []config.Credential
	for _, c := range a.credentials {
		if a.skip(SourceSpend, c.Label) {
			doubtful = append(doubtful, c)
		} else {
			usable = append(usable, c)
		}
	}
	var request, credential string
	for _, c := range append(usable, doubtful...) {
		read := a.read(ctx, src, c)
		if read.Problem == "" {
			return read
		}
		if c.Err != nil {
			credential = cmp.Or(credential, read.Problem)
			continue
		}
		request = read.Problem
		if read.Problem != accessDenied {
			break
		}
	}
	problem := cmp.Or(request, credential, noKey)
	if request == accessDenied {
		problem = cmp.Or(credential, request)
	}
	return Read{Source: src.name, At: a.now(), Problem: problem}
}

// tried leaves out the empty Reads of the sources that were skipped.
func tried(reads []Read) []Read {
	return slices.DeleteFunc(reads, func(r Read) bool { return r.Source == "" })
}

// text makes a name from an answer safe to keep. It will be printed on a
// terminal, and a server could put a key in it.
func (a adapter) text(s string) (string, bool) {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s))
	// Before cutting, so that no part of a key is left.
	for _, c := range a.credentials {
		if c.Key != "" && strings.Contains(s, c.Key) {
			return "", false
		}
	}
	if runes := []rune(s); len(runes) > maxName {
		s = string(runes[:maxName])
	}
	return s, s != ""
}

// atOnce runs the tasks at the same time and waits for all of them. A panic of
// one is passed on to the caller, which may have a screen to restore.
func atOnce(tasks ...func()) {
	var wg sync.WaitGroup
	panicked := make(chan string, len(tasks))
	for _, task := range tasks {
		wg.Go(func() {
			defer func() {
				if p := recover(); p != nil {
					panicked <- fmt.Sprintf("%v\n%s", p, debug.Stack())
				}
			}()
			task()
		})
	}
	wg.Wait()
	select {
	case p := <-panicked:
		panic(p)
	default:
	}
}

// The helpers below take the text of a JSON value, so that no amount goes
// through a float. An empty text is a field that is missing or null.

// amount reads an amount that can be negative.
func amount(s string) (money.Micros, bool) {
	m, err := money.Parse(s)
	return m, err == nil && m >= -maxAmount && m <= maxAmount
}

// cost reads an amount that cannot be negative.
func cost(n json.Number) (money.Micros, bool) {
	m, ok := amount(string(n))
	return m, ok && m >= 0
}

// whole reads a whole number that cannot be negative.
func whole(n json.Number) (int64, bool) {
	v, err := strconv.ParseInt(string(n), 10, 64)
	return v, err == nil && v >= 0
}

// count reads how many there are of something.
func count(n json.Number) (int64, bool) {
	v, ok := whole(n)
	return v, ok && v <= maxCount
}

// optionalCount is count for a number that can be unknown.
func optionalCount(n json.Number) (*int64, bool) {
	if n == "" {
		return nil, true
	}
	v, ok := count(n)
	return &v, ok
}

// percent reads a percentage that can be unknown, multiplying it by scale.
func percent(n json.Number, scale float64) (*float64, bool) {
	if n == "" {
		return nil, true
	}
	v, err := strconv.ParseFloat(string(n), 64)
	v *= scale
	// Written so that it is false for NaN too.
	if err != nil || !(v >= 0 && v <= maxPercent) {
		return nil, false
	}
	return &v, true
}

package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/api"
	"github.com/RaulSeganfreddo/burntop/internal/apitest"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/money"
)

// All keys and values below are made up.

const (
	balanceURL      = "POST api.nano-gpt.com/api/check-balance"
	usageURL        = "GET api.nano-gpt.com/api/v1/usage"
	nanoSubURL      = "GET api.nano-gpt.com/api/subscription/v1/usage"
	deepSeekURL     = "GET api.deepseek.com/user/balance"
	subscriptionURL = "GET api.mistral.ai/v1/billing/subscription"
	budgetURL       = "GET api.mistral.ai/v1/billing/budget"

	chatKey   = "test-chat-key"
	codingKey = "test-coding-key"

	// The 31 days that end today, in UTC.
	from  = "2025-12-09"
	today = "2026-01-08"
)

// now is already the next day in UTC.
func now() time.Time { return time.Date(2026, 1, 7, 23, 30, 0, 0, time.FixedZone("", -3600)) }

var (
	chat    = config.Credential{Label: "chat", Key: chatKey}
	coding  = config.Credential{Label: "coding", Key: codingKey}
	onlyKey = []config.Credential{{Key: chatKey}}
)

func skipNothing(string, string) bool { return false }

type replies = map[string]apitest.Reply

func ok(body string) apitest.Reply { return apitest.Reply{Status: 200, Body: body} }

func status(code int) apitest.Reply { return apitest.Reply{Status: code, Body: `{}`} }

func usage(id int, rows string) apitest.Reply {
	return ok(fmt.Sprintf(`{"apiKey":{"id":%d},"from":%q,"to":%q,"byDayModel":[%s]}`, id, from, today, rows))
}

const goodRow = `{"date":"2026-01-08","model":"madeup-model","costUsd":0.25,"refundedUsd":0,"requests":3,
	"inputTokens":100,"outputTokens":20,"reasoningTokens":0,"cacheReadInputTokens":null}`

func nanoReplies() replies {
	return replies{
		balanceURL: ok(`{"usd_balance":"12.5","nano_balance":"1","usd_spendable_balance":3}`),
		nanoSubURL: ok(`{"active":false,"state":"inactive","weeklyInputTokens":{"percentUsed":0.5,"resetAt":1767830400000}}`),
		usageURL:   usage(7, goodRow),
	}
}

// collect reads a provider and checks that no key is in what it returns.
func collect(t *testing.T, id string, answers replies, credentials ...config.Credential) ([]Read, *apitest.Internet) {
	t.Helper()
	internet := apitest.New(t, answers)
	p := New(id, api.New(internet), credentials, now, skipNothing)
	if p.ID() != id {
		t.Fatalf("ID = %q, want %q", p.ID(), id)
	}
	reads := p.Collect(t.Context())
	text := dump(reads)
	for _, c := range credentials {
		if c.Key != "" && strings.Contains(text, c.Key) {
			t.Errorf("a Read contains a key:\n%s", text)
		}
	}
	for _, r := range reads {
		if !r.At.Equal(now()) {
			t.Errorf("%s %q: At = %v", r.Source, r.Label, r.At)
		}
		if r.Problem != "" && (r.Subscription != nil || r.Quotas != nil || r.Balances != nil || r.Spend != nil) {
			t.Errorf("%s %q: data next to the problem %q", r.Source, r.Label, r.Problem)
		}
	}
	return reads, internet
}

// dump writes out everything in the reads, following pointers.
func dump(reads []Read) string {
	var out strings.Builder
	var walk func(v reflect.Value)
	walk = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Pointer:
			if !v.IsNil() {
				walk(v.Elem())
			}
		case reflect.Slice:
			for i := range v.Len() {
				walk(v.Index(i))
			}
		case reflect.Struct:
			if at, isTime := v.Interface().(time.Time); isTime {
				fmt.Fprintf(&out, "%v ", at)
				return
			}
			for i := range v.NumField() {
				fmt.Fprintf(&out, "%s=", v.Type().Field(i).Name)
				walk(v.Field(i))
			}
		default:
			fmt.Fprintf(&out, "%v ", v.Interface())
		}
	}
	walk(reflect.ValueOf(reads))
	return out.String()
}

// find returns the read of a source and label.
func find(t *testing.T, reads []Read, source, label string) Read {
	t.Helper()
	for _, r := range reads {
		if r.Source == source && r.Label == label {
			return r
		}
	}
	t.Fatalf("no read of %s %q in %s", source, label, dump(reads))
	return Read{}
}

func ptr[T any](v T) *T { return &v }

// same compares the data of a read, ignoring when it was made.
func same(t *testing.T, got, want Read) {
	t.Helper()
	got.At = time.Time{}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %s\nwant %s", dump([]Read{got}), dump([]Read{want}))
	}
}

func TestNewWithAnUnknownID(t *testing.T) {
	if p := New("madeup", api.New(nil), onlyKey, now, skipNothing); p != nil {
		t.Errorf("got %v", p)
	}
}

func TestNanoGPT(t *testing.T) {
	reads, internet := collect(t, "nanogpt", nanoReplies(), chat)
	if len(reads) != 3 {
		t.Fatalf("got %d reads", len(reads))
	}
	same(t, reads[0], Read{Source: SourceBalance, Balances: []Balance{{Currency: "USD", Total: 12_500_000}}})
	// The quotas of an answer without a subscription are ignored.
	same(t, reads[1], Read{Source: SourceSubscription, Subscription: &Subscription{State: SubInactive}})
	same(t, reads[2], Read{Source: SourceSpend, Label: "chat", Spend: &Spend{
		Key: "7", From: from, To: today,
		Rows: []SpendRow{{
			Day: today, Model: "madeup-model", Currency: "USD", Cost: 250_000, Requests: 3,
			Tokens: Tokens{Input: ptr[int64](100), Output: ptr[int64](20), Reasoning: ptr[int64](0)},
		}},
	}})

	if got, want := internet.Queries[usageURL].Encode(), "from="+from+"&group_by=day%2Cmodel&to="+today; got != want {
		t.Errorf("query = %q, want %q", got, want)
	}
	for id, header := range map[string][2]string{
		balanceURL: {"X-Api-Key", chatKey},
		nanoSubURL: {"Authorization", "Bearer " + chatKey},
		usageURL:   {"Authorization", "Bearer " + chatKey},
	} {
		if got := internet.Headers[id]; len(got) != 1 || got[0].Get(header[0]) != header[1] {
			t.Errorf("%s: headers %v", id, got)
		}
	}
}

func TestNanoGPTSubscription(t *testing.T) {
	reset := time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)
	quotas := `"dailyInputTokens":{"percentUsed":1.25,"resetAt":1767830400000},
		"weeklyInputTokens":{"percentUsed":0,"resetAt":null},
		"dailyImages":null`
	wantQuotas := []Quota{
		{Window: "day", UsedPercent: ptr(125.0), ResetsAt: reset},
		{Window: "week", UsedPercent: ptr(0.0)},
	}
	tests := []struct {
		name   string
		body   string
		state  SubState
		quotas []Quota
	}{
		{"active, above 100%", `{"active":true,"state":"active",` + quotas + `}`, SubActive, wantQuotas},
		{"grace", `{"active":true,"state":"grace",` + quotas + `}`, SubActive, wantQuotas},
		{
			"degraded or without a percentage",
			`{"active":true,"state":"active",
				"dailyInputTokens":{"percentUsed":0,"resetAt":null,"degraded":true},
				"dailyImages":{"percentUsed":null,"resetAt":null}}`,
			SubActive,
			[]Quota{{Window: "day"}, {Window: "images"}},
		},
		{"inactive", `{"active":false,"state":"inactive",` + quotas + `}`, SubInactive, nil},
		{"active but inactive", `{"active":true,"state":"inactive",` + quotas + `}`, SubUnknown, nil},
		{"inactive but in grace", `{"active":false,"state":"grace"}`, SubUnknown, nil},
		{"new state", `{"active":true,"state":"madeup",` + quotas + `}`, SubUnknown, nil},
		{"no fields", `{}`, SubUnknown, nil},
		{"no active", `{"state":"inactive"}`, SubUnknown, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answers := nanoReplies()
			answers[nanoSubURL] = ok(tt.body)
			reads, _ := collect(t, "nanogpt", answers, chat)
			same(t, reads[1], Read{Source: SourceSubscription,
				Subscription: &Subscription{State: tt.state}, Quotas: tt.quotas})
		})
	}
}

func TestUnexpectedAnswers(t *testing.T) {
	row := func(old, new string) apitest.Reply {
		return usage(7, goodRow+","+strings.Replace(strings.Replace(goodRow, "2026-01-08", "2026-01-07", 1), old, new, 1))
	}
	quota := func(q string) apitest.Reply {
		return ok(`{"active":true,"state":"active","dailyInputTokens":{"percentUsed":0.1},"weeklyInputTokens":` + q + `}`)
	}
	balance := func(entries ...string) apitest.Reply {
		return ok(`{"balance_infos":[` + strings.Join(entries, ",") + `]}`)
	}
	const usd = `{"currency":"USD","total_balance":"1","granted_balance":"0","topped_up_balance":"1"}`
	budget := func(vibe string) apitest.Reply { return ok(`{"vibe_budget":` + vibe + `}`) }
	window := func(w string) apitest.Reply {
		return budget(`{"included":true,"windows":[{"name":"week","usage_percentage":1},` + w + `]}`)
	}

	nano := map[string][]apitest.Reply{
		balanceURL: {
			ok(``), ok(`<html>`), ok(`null`), ok(`[]`), ok(`{}`), ok(`{"usd_balance":null}`),
			ok(`{"usd_balance":"1000000.000001"}`), ok(`{"usd_balance":"-1000001"}`),
			ok(`{"usd_balance":"madeup"}`), ok(`{"usd_balance":true}`), ok(`{"usd_balance":"1"} {}`),
			{Status: 201, Body: `{"usd_balance":"1"}`}, {Status: 204},
		},
		nanoSubURL: {
			ok(`[]`), ok(`{"active":"true","state":"active"}`),
			quota(`{"percentUsed":-0.1}`), quota(`{"percentUsed":1e999}`), quota(`{"percentUsed":1001}`), quota(`{"percentUsed":"NaN"}`),
			quota(`{"percentUsed":0.1,"resetAt":-1}`), quota(`{"percentUsed":0.1,"resetAt":1.5}`),
			quota(`{"percentUsed":0.1,"resetAt":999999999999999999}`), quota(`5`),
		},
		usageURL: {
			ok(`null`), ok(`{}`),
			ok(fmt.Sprintf(`{"from":%q,"to":%q,"byDayModel":[]}`, from, today)),
			ok(fmt.Sprintf(`{"apiKey":{"id":null},"from":%q,"to":%q,"byDayModel":[]}`, from, today)),
			ok(fmt.Sprintf(`{"apiKey":{"id":1.5},"from":%q,"to":%q,"byDayModel":[]}`, from, today)),
			ok(fmt.Sprintf(`{"apiKey":{"id":1},"from":%q,"to":%q}`, from, today)),
			ok(fmt.Sprintf(`{"apiKey":{"id":1},"from":%q,"to":%q,"byDayModel":null}`, from, today)),
			ok(fmt.Sprintf(`{"apiKey":{"id":1},"from":"2025-12-01","to":%q,"byDayModel":[]}`, today)),
			ok(fmt.Sprintf(`{"apiKey":{"id":1},"from":%q,"to":"2026-01-07","byDayModel":[]}`, from)),
			usage(7, goodRow+","+goodRow), usage(7, strings.Repeat("{},", maxRows)+goodRow),
			row(`"costUsd":0.25`, `"costUsd":9000000000000`), row(`"refundedUsd":0`, `"refundedUsd":1000001`),
			row(`"requests":3`, `"requests":9000000000000000000`), row(`"inputTokens":100`, `"inputTokens":1000000000001`),
			row("2026-01-07", "2025-12-08"), row("2026-01-07", "2026-01-09"), row("2026-01-07", "2026-01-7"),
			row(`"madeup-model"`, `""`), row(`"madeup-model"`, `"\u001b\n"`), row(`"model":"madeup-model",`, ``),
			row(`"costUsd":0.25,`, ``), row(`"costUsd":0.25`, `"costUsd":null`), row(`"costUsd":0.25`, `"costUsd":-1`),
			row(`"refundedUsd":0,`, ``), row(`"refundedUsd":0`, `"refundedUsd":-0.5`),
			row(`"requests":3,`, ``), row(`"requests":3`, `"requests":-3`), row(`"requests":3`, `"requests":1.5`),
			row(`"inputTokens":100`, `"inputTokens":-1`), row(`"outputTokens":20`, `"outputTokens":2.5`),
			row(`"reasoningTokens":0`, `"reasoningTokens":"madeup"`),
			row(`"cacheReadInputTokens":null`, `"cacheReadInputTokens":-1`),
			row(`"cacheReadInputTokens":null`, `"cacheCreationInputTokens":-1`),
		},
	}
	deepSeekBad := map[string][]apitest.Reply{deepSeekURL: {
		ok(`{}`), balance(), balance(usd, usd),
		balance(strings.Replace(usd, "USD", "usd", 1)), balance(strings.Replace(usd, "USD", "US$", 1)),
		balance(usd, strings.Replace(usd, `"currency":"USD",`, ``, 1)),
		balance(strings.Replace(usd, `"total_balance":"1"`, `"total_balance":null`, 1)),
		balance(strings.Replace(usd, `"granted_balance":"0",`, ``, 1)),
		balance(strings.Replace(usd, `"topped_up_balance":"1"`, `"topped_up_balance":""`, 1)),
	}}
	mistralBad := map[string][]apitest.Reply{
		subscriptionURL: {ok(`{}`), ok(`{"plan_name":null}`), ok(`{"plan_name":5}`), ok(`{"plan_name":"\u0007"}`)},
		budgetURL: {
			ok(`{}`), ok(`{"vibe_budget":null}`), ok(`{"merged":true,"vibe_budget":{"included":true}}`),
			budget(`{"included":"yes"}`),
			budget(`{"included":true,"usage_percentage":-1}`),
			budget(`{"included":true,"reset_at":"tomorrow"}`),
			window(`{"name":"","usage_percentage":1}`), window(`{"usage_percentage":1}`),
			window(`{"name":"week","usage_percentage":2}`), window(manyWindows()),
			window(`{"name":"5h","usage_percentage":-1}`), window(`{"name":"5h","usage_percentage":1e999}`),
			window(`{"name":"5h","usage_percentage":1,"resets_at":""}`),
			window(`{"name":"5h","usage_percentage":1,"resets_at":1767830400}`),
		},
	}

	for _, p := range []struct {
		id      string
		answers func() replies
		bad     map[string][]apitest.Reply
		source  map[string]string
	}{
		{"nanogpt", nanoReplies, nano, map[string]string{balanceURL: SourceBalance, nanoSubURL: SourceSubscription, usageURL: SourceSpend}},
		{"deepseek", func() replies { return replies{} }, deepSeekBad, map[string]string{deepSeekURL: SourceBalance}},
		{"mistral", mistralReplies, mistralBad, map[string]string{subscriptionURL: SourceSubscription, budgetURL: SourceQuota}},
	} {
		for url, bad := range p.bad {
			for _, reply := range bad {
				answers := p.answers()
				answers[url] = reply
				reads, _ := collect(t, p.id, answers, onlyKey...)
				for _, r := range reads {
					want := ""
					if r.Source == p.source[url] {
						want = "unexpected answer"
					}
					if r.Problem != want {
						t.Errorf("%s answering %d %s: %s has problem %q, want %q",
							url, reply.Status, reply.Body, r.Source, r.Problem, want)
					}
				}
			}
		}
	}
}

// manyWindows has distinct names, one too many with the one that is there.
func manyWindows() string {
	var windows []string
	for i := range maxItems {
		windows = append(windows, fmt.Sprintf(`{"name":"madeup %d","usage_percentage":1}`, i))
	}
	return strings.Join(windows, ",")
}

func TestAnAnswerAfterMidnight(t *testing.T) {
	// The clock moves on by a day every time somebody looks at it.
	var days atomic.Int64
	clock := func() time.Time { return now().AddDate(0, 0, int(days.Add(1))-1) }
	reads := New("nanogpt", api.New(apitest.New(t, nanoReplies())), onlyKey, clock, skipNothing).Collect(t.Context())
	if r := find(t, reads, SourceSpend, ""); r.Problem != "" || !r.At.Equal(now()) {
		t.Errorf("the spend up to %s seems to be read on %v (problem %q)", today, r.At, r.Problem)
	}
}

func TestAmounts(t *testing.T) {
	answers := nanoReplies()
	answers[balanceURL] = ok(`{"usd_balance":"-3"}`)
	answers[usageURL] = usage(7, `{"date":"2025-12-09","model":"madeup","costUsd":2,"refundedUsd":1.5E-3,"requests":1,
		"inputTokens":null}`)
	reads, _ := collect(t, "nanogpt", answers, chat)
	same(t, reads[0], Read{Source: SourceBalance, Balances: []Balance{{Currency: "USD", Total: -3 * money.Unit}}})
	same(t, reads[2], Read{Source: SourceSpend, Label: "chat", Spend: &Spend{Key: "7", From: from, To: today,
		Rows: []SpendRow{{Day: from, Model: "madeup", Currency: "USD", Cost: 2 * money.Unit, Refunded: 1500, Requests: 1}},
	}})

	answers[usageURL] = usage(7, "")
	reads, _ = collect(t, "nanogpt", answers, chat)
	same(t, reads[2], Read{Source: SourceSpend, Label: "chat", Spend: &Spend{Key: "7", From: from, To: today}})
}

func TestNanoGPTTwoKeys(t *testing.T) {
	answers := nanoReplies()
	answers[usageURL+" Bearer "+codingKey] = usage(8, goodRow)
	reads, internet := collect(t, "nanogpt", answers, chat, coding)
	if len(reads) != 4 {
		t.Fatalf("got %d reads", len(reads))
	}
	for label, id := range map[string]string{"chat": "7", "coding": "8"} {
		if s := find(t, reads, SourceSpend, label).Spend; s == nil || s.Key != id {
			t.Errorf("%s: spend %+v", label, s)
		}
	}
	// The account is read once.
	for _, id := range []string{balanceURL, nanoSubURL} {
		if n := len(internet.Headers[id]); n != 1 {
			t.Errorf("%s: %d requests", id, n)
		}
	}
}

func TestNanoGPTSameKeyTwice(t *testing.T) {
	again := config.Credential{Label: "again", Key: chatKey}
	reads, _ := collect(t, "nanogpt", nanoReplies(), chat, again)
	if find(t, reads, SourceSpend, "chat").Spend == nil {
		t.Error("the first label has no spend")
	}
	same(t, find(t, reads, SourceSpend, "again"), Read{Source: SourceSpend, Label: "again"})
}

func TestNanoGPTDeniedKey(t *testing.T) {
	answers := nanoReplies()
	answers[balanceURL+" "+chatKey] = status(401)
	answers[nanoSubURL+" Bearer "+chatKey] = status(403)
	answers[usageURL+" Bearer "+chatKey] = status(401)
	reads, _ := collect(t, "nanogpt", answers, chat, coding)

	if r := find(t, reads, SourceBalance, ""); r.Problem != "" || len(r.Balances) != 1 {
		t.Errorf("balance: %s", dump([]Read{r}))
	}
	if r := find(t, reads, SourceSubscription, ""); r.Problem != "" || r.Subscription == nil {
		t.Errorf("subscription: %s", dump([]Read{r}))
	}
	same(t, find(t, reads, SourceSpend, "chat"), Read{Source: SourceSpend, Label: "chat", Problem: "access denied"})
	if find(t, reads, SourceSpend, "coding").Spend == nil {
		t.Error("the second key has no spend")
	}
}

func TestNanoGPTOtherProblemsDoNotTryTheNextKey(t *testing.T) {
	answers := nanoReplies()
	answers[balanceURL+" "+chatKey] = status(503)
	reads, internet := collect(t, "nanogpt", answers, chat, coding)
	same(t, reads[0], Read{Source: SourceBalance, Problem: "HTTP 503"})
	if n := len(internet.Headers[balanceURL]); n != 1 {
		t.Errorf("%d balance requests", n)
	}

	// A key that is denied does not hide what happened with the next one.
	answers[balanceURL+" "+chatKey] = status(403)
	answers[balanceURL+" "+codingKey] = status(429)
	reads, _ = collect(t, "nanogpt", answers, chat, coding)
	same(t, reads[0], Read{Source: SourceBalance, Problem: "too many requests"})
}

func TestPlanned(t *testing.T) {
	for id, answers := range map[string]replies{
		"nanogpt":  nanoReplies(),
		"deepseek": {deepSeekURL: status(500)},
		"mistral":  {subscriptionURL: status(500), budgetURL: status(500)},
	} {
		reads, _ := collect(t, id, answers, chat, coding)
		got := make([]Read, len(reads))
		for i, r := range reads {
			got[i] = Read{Source: r.Source, Label: r.Label}
		}
		if want := Planned(id, []string{"chat", "coding"}); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: read %v, planned %v", id, got, want)
		}
	}
}

func TestSkippedSources(t *testing.T) {
	plan := replies{subscriptionURL: ok(`{"plan_name":"EDU"}`), budgetURL: ok(`{"vibe_budget":{"included":false}}`)}
	denied := nanoReplies()
	denied[balanceURL+" "+codingKey] = status(401)
	for _, c := range []struct {
		name, id string
		answers  replies
		skip     []string // source and label
		want     string   // sources and labels that are read
		chat     int      // requests with the first key
	}{
		{"nothing", "nanogpt", nanoReplies(), nil, "balance/ subscription/ spend/chat spend/coding", 3},
		{"a key", "nanogpt", nanoReplies(), []string{"spend/chat"}, "balance/ subscription/ spend/coding", 0},
		{"a key that is still good for the account", "nanogpt", denied, []string{"spend/chat"}, "balance/ subscription/ spend/coding", 1},
		{"the balance", "nanogpt", nanoReplies(), []string{"balance/"}, "subscription/ spend/chat spend/coding", 2},
		{"the plan", "mistral", plan, []string{"subscription/"}, "quota/", 1},
		{"the only source", "deepseek", nil, []string{"balance/"}, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			credentials := []config.Credential{chat, coding}
			if c.id != "nanogpt" {
				credentials = onlyKey
			}
			internet := apitest.New(t, c.answers)
			skip := func(source, label string) bool { return slices.Contains(c.skip, source+"/"+label) }
			var got []string
			for _, r := range New(c.id, api.New(internet), credentials, now, skip).Collect(t.Context()) {
				if r.Problem != "" {
					t.Errorf("%s: %s", r.Source, r.Problem)
				}
				got = append(got, r.Source+"/"+r.Label)
			}
			if got := strings.Join(got, " "); got != c.want {
				t.Errorf("read %q, want %q", got, c.want)
			}
			requests := 0
			for _, all := range internet.Headers {
				for _, h := range all {
					if strings.HasSuffix(h.Get("Authorization")+h.Get("X-Api-Key"), chatKey) {
						requests++
					}
				}
			}
			if requests != c.chat {
				t.Errorf("%d requests with the first key, want %d", requests, c.chat)
			}
		})
	}
}

func TestNanoGPTCredentialError(t *testing.T) {
	broken := config.Credential{Label: "broken", Err: errors.New("MADEUP is not set")}
	reads, internet := collect(t, "nanogpt", nanoReplies(), broken, coding)
	same(t, find(t, reads, SourceSpend, "broken"), Read{Source: SourceSpend, Label: "broken", Problem: "MADEUP is not set"})
	if r := find(t, reads, SourceBalance, ""); r.Problem != "" {
		t.Errorf("balance: %q", r.Problem)
	}
	if find(t, reads, SourceSpend, "coding").Spend == nil || len(internet.Headers[usageURL]) != 1 {
		t.Error("the working key was not used alone")
	}

	// A failed request says more than a key that is missing.
	failing := nanoReplies()
	failing[balanceURL] = status(503)
	reads, _ = collect(t, "nanogpt", failing, broken, coding)
	if r := find(t, reads, SourceBalance, ""); r.Problem != "HTTP 503" {
		t.Errorf("balance: got the problem %q, want the one of the request", r.Problem)
	}

	// A key that is denied says nothing about the one that is missing.
	denied := nanoReplies()
	denied[balanceURL] = status(401)
	reads, _ = collect(t, "nanogpt", denied, coding, broken)
	if r := find(t, reads, SourceBalance, ""); r.Problem != "MADEUP is not set" {
		t.Errorf("balance: got the problem %q, want the one of the missing key", r.Problem)
	}

	reads, internet = collect(t, "nanogpt", replies{}, broken)
	for _, r := range reads {
		if r.Problem != "MADEUP is not set" {
			t.Errorf("%s: %q", r.Source, r.Problem)
		}
	}
	if len(reads) != 3 || len(internet.Headers) != 0 {
		t.Errorf("got %d reads and %d requests", len(reads), len(internet.Headers))
	}
}

// gate holds every request until enough of them are waiting.
type gate struct {
	next    http.RoundTripper
	waiting *sync.WaitGroup
}

func (g gate) RoundTrip(r *http.Request) (*http.Response, error) {
	g.waiting.Done()
	all := make(chan struct{})
	go func() { g.waiting.Wait(); close(all) }()
	select {
	case <-all:
		return g.next.RoundTrip(r)
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func TestRequestsRunInParallel(t *testing.T) {
	for id, requests := range map[string]int{"nanogpt": 4, "mistral": 2} {
		answers := nanoReplies()
		credentials := []config.Credential{chat, coding}
		if id == "mistral" {
			answers, credentials = mistralReplies(), onlyKey
		}
		waiting := &sync.WaitGroup{}
		waiting.Add(requests)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		client := api.New(gate{apitest.New(t, answers), waiting})
		for _, r := range New(id, client, credentials, now, skipNothing).Collect(ctx) {
			if r.Problem != "" {
				t.Errorf("%s %s: %q", id, r.Source, r.Problem)
			}
		}
	}
}

func TestDeepSeek(t *testing.T) {
	reads, internet := collect(t, "deepseek", replies{deepSeekURL: ok(`{"is_available":true,"balance_infos":[
		{"currency":"USD","total_balance":"-0.5","granted_balance":"0.00","topped_up_balance":"-0.5"},
		{"currency":"CNY","total_balance":"100","granted_balance":"10","topped_up_balance":"90"}]}`)}, onlyKey...)
	if len(reads) != 1 {
		t.Fatalf("got %d reads", len(reads))
	}
	same(t, reads[0], Read{Source: SourceBalance, Balances: []Balance{
		{Currency: "USD", Total: -500_000, Granted: ptr[money.Micros](0), ToppedUp: ptr[money.Micros](-500_000)},
		{Currency: "CNY", Total: 100 * money.Unit, Granted: ptr(10 * money.Unit), ToppedUp: ptr(90 * money.Unit)},
	}})
	if got := internet.Headers[deepSeekURL][0].Get("Authorization"); got != "Bearer "+chatKey {
		t.Errorf("Authorization = %q", got)
	}
}

func TestProblems(t *testing.T) {
	tests := []struct {
		reply apitest.Reply
		want  string
	}{
		{status(401), "access denied"},
		{status(403), "access denied"},
		{status(429), "too many requests"},
		{status(500), "HTTP 500"},
		// A request to elsewhere.example would fail the test as unexpected.
		{apitest.Reply{Status: 307, Location: "https://elsewhere.example/steal"}, "HTTP 307"},
		{ok(strings.Repeat(" ", 4<<20+1)), "body too large"},
		{apitest.Reply{Status: 401, Body: `{"error":"bad key ` + chatKey + `"}`}, "access denied"},
	}
	for _, tt := range tests {
		reads, internet := collect(t, "deepseek", replies{deepSeekURL: tt.reply}, onlyKey...)
		same(t, reads[0], Read{Source: SourceBalance, Problem: tt.want})
		if len(internet.Headers) != 1 {
			t.Errorf("%s: requests to %d places", tt.want, len(internet.Headers))
		}
	}
}

func mistralReplies() replies {
	return replies{
		subscriptionURL: ok(`{"plan_name":"EDU","payg_enabled":false}`),
		budgetURL: ok(`{"merged":false,"usage_percentage":99,"api_budget":{"windows":[{"name":"api"}]},"vibe_budget":{
			"included":true,"usage_percentage":43,"reset_at":"2026-01-31T00:00:00Z","windows":[
			{"name":"week","usage_percentage":12.5,"resets_at":null,"included":false,"counts_for":["x"],"used":"madeup"},
			{"name":"madeup","usage_percentage":130,"resets_at":"2026-01-09T01:00:00+01:00"}]}}`),
	}
}

func TestMistral(t *testing.T) {
	reads, _ := collect(t, "mistral", mistralReplies(), onlyKey...)
	if len(reads) != 2 {
		t.Fatalf("got %d reads", len(reads))
	}
	same(t, reads[0], Read{Source: SourceSubscription, Subscription: &Subscription{State: SubActive, Plan: "EDU"}})
	same(t, reads[1], Read{Source: SourceQuota, Quotas: []Quota{
		{Window: "week", UsedPercent: ptr(12.5)},
		{Window: "madeup", UsedPercent: ptr(130.0), ResetsAt: time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)},
	}})

	answers := mistralReplies()
	answers[subscriptionURL] = ok(`{"plan_name":"FREE"}`)
	answers[budgetURL] = status(403)
	reads, _ = collect(t, "mistral", answers, onlyKey...)
	same(t, reads[0], Read{Source: SourceSubscription, Subscription: &Subscription{State: SubInactive, Plan: "FREE"}})
	same(t, reads[1], Read{Source: SourceQuota, Problem: "access denied"})
}

func TestMistralAllowance(t *testing.T) {
	month := []Quota{{Window: "month", UsedPercent: ptr(43.0), ResetsAt: time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)}}
	const used = `"usage_percentage":43,"reset_at":"2026-01-31T00:00:00Z"`
	tests := []struct {
		name string
		vibe string
		want []Quota
	}{
		{"not included", `{"included":false,"initial_budget":5,` + used + `,"windows":[{"name":"week","usage_percentage":0}]}`, nil},
		{"no windows", `{"included":true,` + used + `}`, month},
		{"empty windows", `{"included":true,"windows":[],` + used + `}`, month},
		{"budget above zero", `{"initial_budget":0.5,` + used + `}`, month},
		{"budget as a string", `{"initial_budget":"10",` + used + `}`, month},
		{"budget of zero", `{"initial_budget":0,` + used + `}`, nil},
		{"neither", `{` + used + `}`, nil},
		{"usage unknown", `{"included":true,"usage_percentage":null,"reset_at":null}`, []Quota{{Window: "month"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			answers := mistralReplies()
			answers[budgetURL] = ok(`{"vibe_budget":` + tt.vibe + `}`)
			reads, _ := collect(t, "mistral", answers, onlyKey...)
			same(t, reads[1], Read{Source: SourceQuota, Quotas: tt.want})
		})
	}
}

func TestNamesFromAnswers(t *testing.T) {
	long := strings.Repeat("é", 150)
	answers := mistralReplies()
	answers[subscriptionURL] = ok(`{"plan_name":"\u001b[31mEDU\u001b[0m\u0007\u202e\n"}`)
	answers[budgetURL] = ok(`{"vibe_budget":{"included":true,"windows":[{"name":"` + long + `"}]}}`)
	reads, _ := collect(t, "mistral", answers, onlyKey...)
	if got := reads[0].Subscription.Plan; got != "[31mEDU[0m" {
		t.Errorf("plan = %q", got)
	}
	if got, want := reads[1].Quotas[0].Window, strings.Repeat("é", 100); got != want {
		t.Errorf("window = %q", got)
	}
}

func TestAKeyEchoedInANameIsNotKept(t *testing.T) {
	for _, name := range []string{
		chatKey,
		"model " + codingKey,
		strings.Repeat("x", 95) + chatKey,
		"test-chat" + `\u001b` + "-key",
	} {
		answers := nanoReplies()
		answers[usageURL] = usage(7, strings.Replace(goodRow, "madeup-model", name, 1))
		reads, _ := collect(t, "nanogpt", answers, chat, coding)
		if got := find(t, reads, SourceSpend, "chat").Problem; got != "unexpected answer" {
			t.Errorf("%s: problem %q", name, got)
		}

		answers = mistralReplies()
		answers[subscriptionURL] = ok(`{"plan_name":"` + name + `"}`)
		answers[budgetURL] = ok(`{"vibe_budget":{"included":true,"windows":[{"name":"` + name + `"}]}}`)
		reads, _ = collect(t, "mistral", answers, chat, coding)
		for _, r := range reads {
			if r.Problem != "unexpected answer" {
				t.Errorf("%s: %s has problem %q", name, r.Source, r.Problem)
			}
		}
	}
}

func TestKeysInOtherFieldsAreNotKept(t *testing.T) {
	echo := `"` + chatKey + `"`
	answers := nanoReplies()
	answers[balanceURL] = ok(`{"usd_balance":"1","nanoDepositAddress":` + echo + `}`)
	answers[nanoSubURL] = ok(`{"active":true,"state":` + echo + `}`)
	answers[usageURL] = ok(`{"apiKey":{"id":` + echo + `}}`)
	collect(t, "nanogpt", answers, chat)

	collect(t, "deepseek", replies{deepSeekURL: ok(`{"balance_infos":[{"currency":` + echo + `}]}`)}, chat)
}

func TestWithoutCredentials(t *testing.T) {
	reads, internet := collect(t, "deepseek", replies{})
	same(t, reads[0], Read{Source: SourceBalance, Problem: "no key"})
	if len(internet.Headers) != 0 {
		t.Errorf("%d requests", len(internet.Headers))
	}
}

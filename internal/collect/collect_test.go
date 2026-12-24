package collect

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/apitest"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/status"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// All keys and values below are made up.
const (
	balanceURL      = "POST api.nano-gpt.com/api/check-balance"
	usageURL        = "GET api.nano-gpt.com/api/v1/usage"
	nanoSubURL      = "GET api.nano-gpt.com/api/subscription/v1/usage"
	deepSeekURL     = "GET api.deepseek.com/user/balance"
	subscriptionURL = "GET api.mistral.ai/v1/billing/subscription"
	budgetURL       = "GET api.mistral.ai/v1/billing/budget"
)

var (
	start = time.Date(2026, 1, 8, 10, 0, 0, 0, time.UTC)
	keys  = map[string]string{
		"MADEUP_CODING":   "test-coding-key",
		"MADEUP_CHAT":     "test-chat-key",
		"MADEUP_DEEPSEEK": "test-deepseek-key",
		"MADEUP_MISTRAL":  "test-mistral-key",
	}
	settings = config.Config{Providers: []config.Provider{
		{ID: "nanogpt", Name: "NanoGPT", Enabled: true, Keys: []config.Key{
			{Label: "coding", Env: "MADEUP_CODING"}, {Label: "chat", Env: "MADEUP_CHAT"},
		}},
		{ID: "deepseek", Name: "DeepSeek", Enabled: true, Keys: []config.Key{{Env: "MADEUP_DEEPSEEK"}}},
		{ID: "mistral", Name: "Mistral", Enabled: true, Keys: []config.Key{{Env: "MADEUP_MISTRAL"}}},
	}}
)

func ok(body string) apitest.Reply { return apitest.Reply{Status: 200, Body: body} }

func deepSeekBalance(total string) apitest.Reply {
	return ok(`{"is_available":true,"balance_infos":[{"currency":"USD","total_balance":"` + total +
		`","granted_balance":"0.00","topped_up_balance":"` + total + `"}]}`)
}

func usage(id, rows string) apitest.Reply {
	return ok(`{"apiKey":{"id":` + id + `},"from":"2025-12-09","to":"2026-01-08","byDayModel":[` + rows + `]}`)
}

func replies() map[string]apitest.Reply {
	return map[string]apitest.Reply{
		balanceURL: ok(`{"usd_balance":"7.10"}`),
		nanoSubURL: ok(`{"active":false,"state":"inactive","weeklyInputTokens":{"percentUsed":0.5}}`),
		usageURL + " Bearer test-coding-key": usage("1", `
			{"date":"2026-01-08","model":"madeup-a","requests":2,"costUsd":0.25,"refundedUsd":0},
			{"date":"2026-01-08","model":"madeup-b","requests":1,"costUsd":0.05,"refundedUsd":0.1},
			{"date":"2026-01-05","model":"madeup-a","requests":9,"costUsd":3,"refundedUsd":0}`),
		usageURL + " Bearer test-chat-key": usage("2", `
			{"date":"2025-12-20","model":"madeup-a","requests":4,"costUsd":1.5,"refundedUsd":0}`),
		deepSeekURL:     deepSeekBalance("3.55"),
		subscriptionURL: ok(`{"plan_name":"EDU"}`),
		budgetURL: ok(`{"vibe_budget":{"included":true,"windows":[
			{"name":"week","usage_percentage":44.4,"resets_at":"2026-01-11T12:00:00Z"},
			{"name":"month","usage_percentage":19,"resets_at":null}]}}`),
	}
}

func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func run(t *testing.T, cfg config.Config, st *store.Store, transport http.RoundTripper, at time.Time) (string, bool) {
	t.Helper()
	var out strings.Builder
	done, err := Run(t.Context(), &out, cfg, st, Options{
		Transport: transport,
		Getenv:    func(name string) string { return keys[name] },
		Now:       func() time.Time { return at },
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String(), done
}

func show(t *testing.T, cfg config.Config, st *store.Store, now time.Time) string {
	t.Helper()
	providers, err := status.Load(t.Context(), cfg, st, now)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := status.Write(&out, providers, now); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func want(t *testing.T, got, want string) {
	t.Helper()
	// Column alignment is not under test.
	flat := func(s string) string {
		var lines []string
		for line := range strings.Lines(strings.TrimSpace(s)) {
			lines = append(lines, strings.Join(strings.Fields(line), " "))
		}
		return strings.Join(lines, "\n")
	}
	if flat(got) != flat(want) {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestCollectAndShow(t *testing.T) {
	st := open(t)
	out, done := run(t, settings, st, apitest.New(t, replies()), start)
	if !done {
		t.Error("every source answered, but the outcome is a failure")
	}
	want(t, out, "NanoGPT: ok\nDeepSeek: ok\nMistral: ok\n")

	const first = `
NanoGPT  PAYG
  balance  $7.10  2m ago
  spend     today    7 days   30 days  
    chat    $0.00    $0.00    $1.50    2m ago
    coding  $0.2000  $3.20    $3.20    2m ago
    total   $0.2000  $3.20    $4.70    2m ago

DeepSeek  PAYG
  balance  $3.55  2m ago
  spend    today   7 days  30 days  
    total  ~$0.00  ~$0.00  ~$0.00   2m ago
    counted since 8 Jan 10:00

Mistral  EDU
  month  19%  no reset time    2m ago
  week   44%  resets in 3d 1h  2m ago

Days start at midnight UTC. ~ is an estimate from the changes of the balance.
`
	want(t, show(t, settings, st, start.Add(2*time.Minute)), first)

	// The same answers again: only the age changes.
	run(t, settings, st, apitest.New(t, replies()), start.Add(time.Minute))
	want(t, show(t, settings, st, start.Add(3*time.Minute)), first)
}

func TestFailuresKeepTheLastValues(t *testing.T) {
	st := open(t)
	run(t, settings, st, apitest.New(t, replies()), start)

	bad := replies()
	bad[usageURL+" Bearer test-chat-key"] = apitest.Reply{Status: 401}
	bad[deepSeekURL] = deepSeekBalance("3.05")
	bad[budgetURL] = apitest.Reply{Status: 503}
	out, done := run(t, settings, st, apitest.New(t, bad), start.Add(time.Hour))
	if done {
		t.Error("a failure reported as a success")
	}
	want(t, out, `
NanoGPT:
  spend, key "chat": access denied
DeepSeek: ok
Mistral:
  quota: HTTP 503
`)
	want(t, show(t, settings, st, start.Add(time.Hour)), `
NanoGPT  PAYG
  balance  $7.10  just now
  spend     today    7 days   30 days  
    chat    $0.00    $0.00    $1.50    1h ago
    coding  $0.2000  $3.20    $3.20    just now
    total   $0.2000  $3.20    $4.70    1h ago
  ! spend, key "chat": access denied (last read 1h ago)

DeepSeek  PAYG
  balance  $3.05  just now
  spend    today     7 days    30 days   
    total  ~$0.5000  ~$0.5000  ~$0.5000  just now
    counted since 8 Jan 10:00

Mistral  EDU
  month  19%  no reset time     1h ago
  week   44%  resets in 3d 1h   1h ago
  ! quota: HTTP 503 (last read 1h ago)

Days start at midnight UTC. ~ is an estimate from the changes of the balance.
`)
}

func TestTheNextDayIsUnknownUntilItIsRead(t *testing.T) {
	st := open(t)
	run(t, settings, st, apitest.New(t, replies()), start)
	want(t, show(t, settings, st, start.AddDate(0, 0, 4)), `
NanoGPT  PAYG
  balance  $7.10  4d ago
  spend     today    7 days   30 days  
    chat    unknown  $0.00+   $1.50+   4d ago
    coding  unknown  $0.2000+  $3.20+   4d ago
    total   unknown  $0.2000+  $4.70+   4d ago

DeepSeek  PAYG
  balance  $3.55  4d ago
  spend    today    7 days   30 days  
    total  unknown  ~$0.00+  ~$0.00+  4d ago
    counted since 8 Jan 10:00

Mistral  EDU
  month  19%      no reset time    4d ago
  week   unknown  reset 22h ago  4d ago

Days start at midnight UTC. ~ is an estimate from the changes of the balance.
+ means that some of the spend is missing: it was not read today.
`)
}

func TestAProviderThatIsOffIsNotRead(t *testing.T) {
	st := open(t)
	cfg := config.Config{Providers: []config.Provider{
		{ID: "nanogpt", Name: "NanoGPT", Keys: []config.Key{{Env: "MADEUP_CODING"}}},
	}}
	out, done := run(t, cfg, st, apitest.New(t, nil), start)
	want(t, out, "Nothing to read: no provider with an API key is turned on, or no key is set.\n")
	if !done {
		t.Error("nothing to read reported as a failure")
	}
	want(t, show(t, cfg, st, start), "Nothing to show: no provider is turned on, or no data was collected yet.\n")
}

func TestWithoutAFileOnlyTheKeysThatAreSetCount(t *testing.T) {
	st := open(t)
	cfg := config.Config{Default: true, Providers: []config.Provider{
		{ID: "deepseek", Name: "DeepSeek", Enabled: true, Keys: []config.Key{{Env: "MADEUP_DEEPSEEK"}}},
		{ID: "mistral", Name: "Mistral", Enabled: true, Keys: []config.Key{{Env: "MADEUP_NOT_SET"}}},
	}}
	out, done := run(t, cfg, st, apitest.New(t, replies()), start)
	want(t, out, "DeepSeek: ok\n")
	if !done || strings.Contains(show(t, cfg, st, start), "Mistral") {
		t.Error("a provider that nobody asked for is not left out")
	}

	// With a file, the same key is a problem.
	cfg.Default = false
	out, done = run(t, cfg, st, apitest.New(t, replies()), start)
	want(t, out, `
DeepSeek: ok
Mistral:
  subscription: MADEUP_NOT_SET is not set
  quota: MADEUP_NOT_SET is not set
`)
	if done {
		t.Error("a missing key reported as a success")
	}
}

// nano has only NanoGPT, with these labels. Each one has the variable of the
// key it stands for.
func nano(keys ...config.Key) config.Config {
	return config.Config{Providers: []config.Provider{{ID: "nanogpt", Name: "NanoGPT", Enabled: true, Keys: keys}}}
}

func TestChangingTheLabels(t *testing.T) {
	const (
		footer  = "\nDays start at midnight UTC. ~ is an estimate from the changes of the balance.\n"
		partial = "+ means that some of the spend is missing: it was not read today.\n"
	)
	coding := config.Key{Label: "coding", Env: "MADEUP_CODING"}
	chat := config.Key{Label: "chat", Env: "MADEUP_CHAT"}
	later := start.Add(time.Hour)

	for _, c := range []struct {
		name          string
		before, after config.Config
		then          config.Config // if set, one more collect in between
		// The second collect uses the new configuration, unless it is skipped.
		skip bool
		at   time.Time
		want string
	}{
		{
			name:   "labels added",
			before: nano(config.Key{Env: "MADEUP_CODING"}), after: nano(coding, chat), at: later,
			want: `
NanoGPT  PAYG
  balance  $7.10  just now
  spend     today    7 days  30 days
    chat    $0.00    $0.00   $1.50    just now
    coding  $0.2000  $3.20   $3.20    just now
    total   $0.2000  $3.20   $4.70    just now
` + footer,
		},
		{
			name:   "label renamed",
			before: nano(coding), after: nano(config.Key{Label: "work", Env: "MADEUP_CODING"}), at: later,
			want: `
NanoGPT  PAYG
  balance  $7.10  just now
  spend    today    7 days  30 days
    work   $0.2000  $3.20   $3.20    just now
    total  $0.2000  $3.20   $3.20    just now
` + footer,
		},
		{
			// The spend is still the reported one, not an estimate.
			name:   "label renamed and not read yet",
			before: nano(coding), after: nano(config.Key{Label: "work", Env: "MADEUP_CODING"}), skip: true, at: later,
			want: `
NanoGPT  PAYG
  balance  $7.10  1h ago
  spend     today     7 days   30 days
    coding  $0.2000   $3.20    $3.20    1h ago
    work    unknown   unknown  unknown  never read
    total   $0.2000+  $3.20+   $3.20+   1h ago
` + footer + partial,
		},
		{
			// Nobody knows what a removed key spends now, so it is not zero.
			name:   "key removed",
			before: nano(coding, chat), after: nano(chat), at: start.AddDate(0, 0, 1),
			want: `
NanoGPT  PAYG
  balance  $7.10  just now
  spend     today    7 days  30 days
    chat    $0.00    $0.00   $1.50    just now
    coding  unknown  $3.20+  $3.20+   1d ago
    total   $0.00    $3.20   $4.70    just now
` + footer + partial,
		},
		{
			// The old read of "work" was of the key that is now "office".
			name:   "label given to a new key",
			before: nano(config.Key{Label: "work", Env: "MADEUP_CODING"}),
			then:   nano(config.Key{Label: "office", Env: "MADEUP_CODING"}),
			after:  nano(config.Key{Label: "office", Env: "MADEUP_CODING"}, config.Key{Label: "work", Env: "MADEUP_CHAT"}),
			skip:   true, at: later,
			want: `
NanoGPT  PAYG
  balance  $7.10  59m ago
  spend     today     7 days   30 days
    office  $0.2000   $3.20    $3.20    59m ago
    work    unknown   unknown  unknown  never read
    total   $0.2000+  $3.20+   $3.20+   59m ago
` + footer + partial,
		},
		{
			name:   "same key twice",
			before: nano(coding), after: nano(coding, config.Key{Label: "again", Env: "MADEUP_CODING"}), at: later,
			want: `
NanoGPT  PAYG
  balance  $7.10  just now
  spend     today    7 days  30 days
    coding  $0.2000  $3.20   $3.20    just now
    total   $0.2000  $3.20   $3.20    just now
` + footer,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := open(t)
			run(t, c.before, st, apitest.New(t, replies()), start)
			if c.then.Providers != nil {
				run(t, c.then, st, apitest.New(t, replies()), start.Add(time.Minute))
			}
			if !c.skip {
				answers := replies()
				if day := c.at.Format(time.DateOnly); day != "2026-01-08" {
					for id, r := range answers {
						r.Body = strings.NewReplacer(`"from":"2025-12-09"`, `"from":"2025-12-10"`,
							`"to":"2026-01-08"`, `"to":"`+day+`"`).Replace(r.Body)
						answers[id] = r
					}
				}
				if out, done := run(t, c.after, st, apitest.New(t, answers), c.at); !done {
					t.Error(out)
				}
			}
			want(t, show(t, c.after, st, c.at), c.want)
		})
	}
}

func TestAnAbsurdAnswerDoesNotHideTheOthers(t *testing.T) {
	st := open(t)
	bad := replies()
	bad[usageURL+" Bearer test-coding-key"] = usage("1", `
		{"date":"2026-01-08","model":"a","requests":1,"costUsd":9000000000000,"refundedUsd":0},
		{"date":"2026-01-08","model":"b","requests":1,"costUsd":9000000000000,"refundedUsd":0}`)
	out, done := run(t, settings, st, apitest.New(t, bad), start)
	want(t, out, "NanoGPT:\n  spend, key \"coding\": unexpected answer\nDeepSeek: ok\nMistral: ok\n")
	if done {
		t.Error("an absurd answer reported as a success")
	}
	if text := show(t, settings, st, start); !strings.Contains(text, "$3.55") || !strings.Contains(text, "$1.50") {
		t.Errorf("the good values are not shown:\n%s", text)
	}
}

package doctor

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/apitest"
	"github.com/RaulSeganfreddo/burntop/internal/config"
)

// All keys and values below are made up.
var testKeys = map[string]string{
	"NANOGPT_API_KEY":  "test-nanogpt-key",
	"DEEPSEEK_API_KEY": "test-deepseek-key",
	"MISTRAL_API_KEY":  "test-mistral-key",
}

const (
	balanceURL      = "POST api.nano-gpt.com/api/check-balance"
	usageURL        = "GET api.nano-gpt.com/api/v1/usage"
	nanoSubURL      = "GET api.nano-gpt.com/api/subscription/v1/usage"
	deepSeekURL     = "GET api.deepseek.com/user/balance"
	subscriptionURL = "GET api.mistral.ai/v1/billing/subscription"
	budgetURL       = "GET api.mistral.ai/v1/billing/budget"
)

type reply = apitest.Reply

func goodReplies() map[string]reply {
	return map[string]reply{
		balanceURL: {Status: 200, Body: `{"usd_balance":"98.7654","nano_balance":"1.2345","nanoDepositAddress":"nano_madeup"}`},
		usageURL: {Status: 200, Body: `{"object":"usage","byDayModel":[
			{"date":"2026-01-02","model":"madeup-model","requests":4321,"netCostUsd":0.98765}]}`},
		nanoSubURL: {Status: 200, Body: `{"active":false,"state":"inactive","dailyInputTokens":null}`},
		deepSeekURL: {Status: 200, Body: `{"is_available":true,"balance_infos":[
			{"currency":"USD","total_balance":"76.54","granted_balance":"0.00","topped_up_balance":"76.54"}]}`},
		subscriptionURL: {Status: 200, Body: `{"enterprise":false,"payg_enabled":false,"plan_name":"EDU","vibe_payg_enabled":false}`},
		budgetURL: {Status: 200, Body: `{"vibe_budget":{"usage_percentage":43.21,"reset_at":"2026-01-31T00:00:00Z",
			"windows":[{"name":"week","usage_percentage":12,"resets_at":null},{"name":"madeup","usage_percentage":3.5,"resets_at":"2026-01-09T00:00:00Z"}]}}`},
	}
}

// defaultConfig is the configuration without a file.
func defaultConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.Load(t.TempDir() + "/config.toml")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// fileConfig is the configuration from a file with this content.
func fileConfig(t *testing.T, content string) config.Config {
	t.Helper()
	path := t.TempDir() + "/config.toml"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func runDoctor(t *testing.T, cfg config.Config, transport http.RoundTripper, keys map[string]string) (string, bool) {
	t.Helper()
	var out strings.Builder
	ok := Run(t.Context(), &out, cfg, Options{
		Transport: transport,
		Getenv:    func(name string) string { return keys[name] },
		// Already the next day in UTC.
		Now: func() time.Time {
			return time.Date(2026, 1, 7, 23, 30, 0, 0, time.FixedZone("", -3600))
		},
	})
	for _, key := range keys {
		if key = strings.TrimSpace(key); key != "" && strings.Contains(out.String(), key) {
			t.Errorf("the report contains a key:\n%s", out.String())
		}
	}
	return out.String(), ok
}

func wantContains(t *testing.T, out string, wants ...string) {
	t.Helper()
	// Column alignment is not under test.
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range wants {
		if !strings.Contains(flat, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestReportsFieldsAndTypesWithoutValues(t *testing.T) {
	net := apitest.New(t, goodReplies())
	out, ok := runDoctor(t, defaultConfig(t), net, testKeys)
	if !ok {
		t.Errorf("every source answered, but the outcome is a failure:\n%s", out)
	}
	wantContains(t, out,
		"HTTP 200 OK",
		"usd_balance string (decimal)",
		"byDayModel[].date string (date)",
		"byDayModel[].requests integer",
		"byDayModel[].netCostUsd number",
		"active boolean",
		"state string (a documented value)",
		"dailyInputTokens null",
		"balance_infos[].currency string (a documented value)",
		"vibe_budget.windows[].resets_at null | string (timestamp)",
		"vibe_budget.windows[].name string (NOT a documented value) | string (a documented value)",
		"documented but absent: api_budget,",
	)
	for _, value := range []string{
		"98.7654", "nano_madeup", "madeup", "4321", "0.98765", "2026-01", "76.54", "43.21",
		"inactive", "USD", "EDU",
	} {
		if strings.Contains(out, value) {
			t.Errorf("the report contains the value %q:\n%s", value, out)
		}
	}
}

// sent returns the values of a header in the requests to id, sorted.
func sent(f *apitest.Internet, id, header string) []string {
	var values []string
	for _, h := range f.Headers[id] {
		values = append(values, h.Get(header))
	}
	slices.Sort(values)
	return values
}

func TestSendsEachKeyOnlyToItsProvider(t *testing.T) {
	net := apitest.New(t, goodReplies())
	runDoctor(t, defaultConfig(t), net, testKeys)

	want := map[string][2]string{
		balanceURL:      {"X-Api-Key", "test-nanogpt-key"},
		usageURL:        {"Authorization", "Bearer test-nanogpt-key"},
		nanoSubURL:      {"Authorization", "Bearer test-nanogpt-key"},
		deepSeekURL:     {"Authorization", "Bearer test-deepseek-key"},
		subscriptionURL: {"Authorization", "Bearer test-mistral-key"},
		budgetURL:       {"Authorization", "Bearer test-mistral-key"},
	}
	for id, header := range want {
		if got := sent(net, id, header[0]); !slices.Equal(got, header[1:]) {
			t.Errorf("%s: %s = %q, want %q", id, header[0], got, header[1])
		}
	}
	if len(net.Headers) != len(want) {
		t.Errorf("got %d different requests, want %d", len(net.Headers), len(want))
	}
	if got, want := net.Queries[usageURL].Encode(), "from=2026-01-02&group_by=day%2Cmodel&to=2026-01-08"; got != want {
		t.Errorf("usage query = %q, want %q", got, want)
	}
}

func TestSkipsProvidersWithoutAKey(t *testing.T) {
	net := apitest.New(t, goodReplies())
	out, ok := runDoctor(t, defaultConfig(t), net, map[string]string{
		"DEEPSEEK_API_KEY": " test-deepseek-key\n",
	})
	if !ok {
		t.Errorf("a missing key is not a failure without a configuration file:\n%s", out)
	}
	wantContains(t, out,
		"skipped: NANOGPT_API_KEY is not set",
		"skipped: MISTRAL_API_KEY is not set",
	)
	if len(net.Headers) != 1 {
		t.Errorf("got %d requests, want only the DeepSeek one", len(net.Headers))
	}
}

func TestUnusableKeyIsAFailure(t *testing.T) {
	net := apitest.New(t, goodReplies())
	out, ok := runDoctor(t, defaultConfig(t), net, map[string]string{
		"DEEPSEEK_API_KEY": "test-deepseek-key",
		"MISTRAL_API_KEY":  "test-mistral-key\nsecond line",
	})
	if ok {
		t.Error("a key that cannot be used reported as a success")
	}
	wantContains(t, out, "skipped: MISTRAL_API_KEY contains characters that cannot be part of a key")
	if len(net.Headers) != 1 {
		t.Errorf("got %d requests, want only the DeepSeek one", len(net.Headers))
	}
}

func TestProvidersThatAreOffAreNotTried(t *testing.T) {
	net := apitest.New(t, goodReplies())
	cfg := fileConfig(t, `
[providers.deepseek]
[providers.mistral]
enabled = false
`)
	out, ok := runDoctor(t, cfg, net, testKeys)
	if !ok {
		t.Errorf("a provider that is off is not a failure:\n%s", out)
	}
	wantContains(t, out,
		"NanoGPT skipped: not turned on in the configuration",
		"Mistral skipped: not turned on in the configuration",
		"DeepSeek balance:",
	)
	if len(net.Headers) != 1 {
		t.Errorf("got %d requests, want only the DeepSeek one", len(net.Headers))
	}
}

func TestAVariableNamedInTheFileMustBeSet(t *testing.T) {
	cfg := fileConfig(t, `
[providers.deepseek]
key_env = "MADEUP_DEEPSEEK"
[providers.mistral]
`)
	out, ok := runDoctor(t, cfg, apitest.New(t, goodReplies()), testKeys)
	if ok {
		t.Error("an unset variable named in the file reported as a success")
	}
	wantContains(t, out,
		"DeepSeek skipped: MADEUP_DEEPSEEK is not set",
		"plan_name string (a documented value)",
	)
}

const twoKeys = `
[providers.nanogpt]
[[providers.nanogpt.keys]]
label = "coding"
key_env = "MADEUP_CODING"
[[providers.nanogpt.keys]]
label = "chat"
key_env = "MADEUP_CHAT"
`

var twoKeyValues = map[string]string{
	"MADEUP_CODING": "test-coding-key",
	"MADEUP_CHAT":   "test-chat-key",
}

func TestTriesEveryLabelledKey(t *testing.T) {
	net := apitest.New(t, goodReplies())
	out, ok := runDoctor(t, fileConfig(t, twoKeys), net, twoKeyValues)
	if !ok {
		t.Errorf("every source answered, but the outcome is a failure:\n%s", out)
	}
	for _, id := range []string{usageURL, nanoSubURL} {
		want := []string{"Bearer test-chat-key", "Bearer test-coding-key"}
		if got := sent(net, id, "Authorization"); !slices.Equal(got, want) {
			t.Errorf("%s: got %q, want %q", id, got, want)
		}
	}
	want := []string{"test-chat-key", "test-coding-key"}
	if got := sent(net, balanceURL, "X-Api-Key"); !slices.Equal(got, want) {
		t.Errorf("%s: got %q, want %q", balanceURL, got, want)
	}

	first, second, found := strings.Cut(out, `NanoGPT, key "chat"`)
	if !found || !strings.Contains(first, `NanoGPT, key "coding"`) {
		t.Fatalf("missing the key headings:\n%s", out)
	}
	wantContains(t, first, "usd_balance string (decimal)", "byDayModel[].date string (date)")
	wantContains(t, second, `HTTP 200 OK same fields as with key "coding"`)
	if strings.Contains(second, "usd_balance") || strings.Contains(second, "byDayModel") {
		t.Errorf("the same fields are listed twice:\n%s", out)
	}
}

func TestKeyCommands(t *testing.T) {
	// A command fails if another one is running: they must take turns.
	lock := filepath.Join(t.TempDir(), "lock")
	script := `mkdir "$1" && sleep 0.05 && rmdir "$1" && echo "$2"`
	command := func(key string) []string { return []string{"sh", "-c", script, "sh", lock, key} }
	cfg := config.Config{Providers: []config.Provider{
		{ID: "nanogpt", Enabled: true, Keys: []config.Key{
			{Label: "coding", Command: command("test-coding-key")},
			{Label: "broken", Command: []string{"sh", "-c", "echo madeup-secret; echo madeup-secret >&2; exit 3"}},
			{Label: "chat", Command: command("test-chat-key")},
		}},
		{ID: "deepseek", Enabled: true, Keys: []config.Key{{Command: command("test-deepseek-key")}}},
	}}
	net := apitest.New(t, goodReplies())
	out, ok := runDoctor(t, cfg, net, nil)
	if ok {
		t.Error("a failing key command reported as a success")
	}
	wantContains(t, out,
		`NanoGPT, key "broken" skipped: the key command failed: exit status 3`,
		`NanoGPT, key "chat" balance:`,
	)
	if strings.Contains(out, "madeup-secret") {
		t.Errorf("the report shows the command or its output:\n%s", out)
	}
	want := []string{"Bearer test-chat-key", "Bearer test-coding-key"}
	if got := sent(net, usageURL, "Authorization"); !slices.Equal(got, want) {
		t.Errorf("%s: got %q, want %q", usageURL, got, want)
	}
	if got := sent(net, deepSeekURL, "Authorization"); !slices.Equal(got, []string{"Bearer test-deepseek-key"}) {
		t.Errorf("%s: got %q", deepSeekURL, got)
	}
}

func TestOneFailingKeyDoesNotHideTheOther(t *testing.T) {
	t.Run("rejected by the server", func(t *testing.T) {
		replies := goodReplies()
		replies[usageURL+" Bearer test-coding-key"] = reply{Status: 401, Body: `{}`}
		replies[nanoSubURL+" Bearer test-chat-key"] = reply{Status: 200, Body: `{"active":true}`}
		out, ok := runDoctor(t, fileConfig(t, twoKeys), apitest.New(t, replies), twoKeyValues)
		if ok {
			t.Error("a rejected key reported as a success")
		}
		_, second, _ := strings.Cut(out, `NanoGPT, key "chat"`)
		// The usage fields have no earlier successful answer to refer to,
		// and the subscription ones differ.
		wantContains(t, second, "byDayModel[].date string (date)", "active boolean",
			`same fields as with key "coding"`)
	})
	t.Run("not available", func(t *testing.T) {
		net := apitest.New(t, goodReplies())
		out, ok := runDoctor(t, fileConfig(t, twoKeys), net, map[string]string{
			"MADEUP_CHAT": "test-chat-key",
		})
		if ok {
			t.Error("a key that is missing reported as a success")
		}
		wantContains(t, out,
			`NanoGPT, key "coding" skipped: MADEUP_CODING is not set`,
			`NanoGPT, key "chat" balance:`,
			"usd_balance string (decimal)",
		)
		if strings.Contains(out, "same fields") {
			t.Errorf("fields compared with a key that was not tried:\n%s", out)
		}
	})
}

func TestFailureDoesNotHideOtherSources(t *testing.T) {
	replies := goodReplies()
	replies[budgetURL] = reply{Status: 403, Body: `{"detail":"no access for test-mistral-key"}`}
	replies[usageURL] = reply{Status: 503, Body: "<html><body>secret page</body></html>"}
	replies[balanceURL] = reply{Status: 200}
	out, ok := runDoctor(t, defaultConfig(t), apitest.New(t, replies), testKeys)
	if ok {
		t.Error("failed sources reported as a success")
	}
	wantContains(t, out,
		"HTTP 403 Forbidden: access denied detail string",
		"HTTP 503 Service Unavailable body is not JSON, looks like text/html",
		"HTTP 200 OK empty body",
		"plan_name string (a documented value)",
	)
	if strings.Contains(out, "secret page") || strings.Contains(out, "no access") {
		t.Errorf("the report contains an error message from the server:\n%s", out)
	}
	if strings.Contains(out, "documented but absent: vibe") {
		t.Errorf("an error body was compared with the documented fields:\n%s", out)
	}
}

func TestDoesNotFollowRedirects(t *testing.T) {
	replies := goodReplies()
	replies[balanceURL] = reply{Status: 307, Location: "https://elsewhere.example/steal"}
	// A request to elsewhere.example would fail the test as unexpected.
	out, ok := runDoctor(t, defaultConfig(t), apitest.New(t, replies), testKeys)
	if ok {
		t.Error("a redirect reported as a success")
	}
	wantContains(t, out, "HTTP 307 Temporary Redirect: redirect not followed")
	if strings.Contains(out, "elsewhere") {
		t.Errorf("the report contains the redirect target:\n%s", out)
	}
}

type blockedTransport struct{}

func (blockedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	var out strings.Builder
	ok := Run(ctx, &out, defaultConfig(t), Options{
		Transport: blockedTransport{},
		Getenv:    func(name string) string { return testKeys[name] },
	})
	if ok {
		t.Error("a timeout reported as a success")
	}
	wantContains(t, out.String(), "no answer: timed out")
}

func shapeLines(t *testing.T, body string, fields ...string) []string {
	t.Helper()
	value, err := decode([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	s := newShape(fields, nil)
	s.add(value)
	lines := s.lines(true)
	for i := range lines {
		lines[i] = strings.Join(strings.Fields(lines[i]), " ")
	}
	return lines
}

func TestShape(t *testing.T) {
	tests := []struct {
		name   string
		body   string
		fields []string
		want   []string
	}{
		{
			name:   "names that may be data are hidden",
			body:   `{"2026-01-02":1,"madeup-model":2,"\u001b[31m":3,"user1":4,"5h":5}`,
			fields: []string{"5h"},
			want:   []string{"5h integer", "<hidden name> integer, not documented"},
		},
		{
			name:   "field present in some elements only",
			body:   `{"rows":[{"a":1,"b":"true"},{"a":2.5}]}`,
			fields: []string{"rows", "rows[].a", "rows[].b"},
			want:   []string{"rows array", "rows[].a integer | number", "rows[].b string (boolean), sometimes absent"},
		},
		{
			name:   "fields of a null object or an empty array are not reported as absent",
			body:   `{"quota":null,"rows":[]}`,
			fields: []string{"quota", "quota.used", "rows", "rows[].a", "extra?"},
			want:   []string{"quota null", "rows array (empty)"},
		},
		{
			name:   "children follow their parent",
			body:   `{"byDayModel":[],"byDay":[{"date":""}]}`,
			fields: []string{"byDay", "byDayModel", "byDay[].date"},
			want:   []string{"byDay array", "byDay[].date string (empty)", "byDayModel array (empty)"},
		},
		{
			name: "top level that is not an object",
			body: `["a","b"]`,
			want: []string{"(top level) array", "[] string"},
		},
		{
			name: "nesting is limited",
			body: strings.Repeat("[", 5000) + strings.Repeat("]", 5000),
			want: []string{
				"(top level) array", "[] array", "[][] array", "[][][] array", "[][][][] array",
				"[][][][][] array", "[][][][][][] array", "[][][][][][][] array",
				"[][][][][][][][] array (too deep, contents ignored)",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shapeLines(t, tt.body, tt.fields...); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestDecodeRejectsTrailingData(t *testing.T) {
	if _, err := decode([]byte(`{"a":1} {"b":2}`)); err == nil {
		t.Error("two JSON documents accepted as one")
	}
}

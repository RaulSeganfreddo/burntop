package claude

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// Every value below is made up. private stands for what the document holds
// besides the limits: it must not be kept or shown.
const private = "PRIVATE-made-up-path"

// With this variable, the test binary behaves as "ingest" with the command in
// it, to test what only a real process shows.
const asIngest = "BURNTOP_TEST_INGEST"

func TestMain(m *testing.M) {
	if command, ok := os.LookupEnv(asIngest); ok {
		os.Exit(Ingest(os.Stdin, os.Stdout, os.Stderr, command))
	}
	if _, ok := os.LookupEnv(asUsage); ok {
		out, err := RunUsage(context.Background())
		// Time for a signal that was sent again to arrive.
		time.Sleep(time.Second)
		os.Stdout.Write(out)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// isolate points every directory that could be reached to a temporary one.
func isolate(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	return dir
}

func writeConfig(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "burntop", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func database() string {
	return filepath.Join(os.Getenv("XDG_DATA_HOME"), "burntop", "usage.db")
}

// The resets are far in the future, so that the windows are not over.
const reset5h, reset7d = 4_000_000_000, 4_000_500_000

// document is what Claude Code sends, with these windows.
func document(windows string) string {
	return `{"session_id":"made-up-session","session_name":"` + private + `","cwd":"/` + private + `",` +
		`"workspace":{"current_dir":"/` + private + `"},"cost":{"total_api_duration_ms":2300,"total_cost_usd":1.5}` +
		windows + `}`
}

func window(name string, used float64, reset int64) string {
	return fmt.Sprintf(`%q:{"used_percentage":%v,"resets_at":%d}`, name, used, reset)
}

var both = document(`,"rate_limits":{` + window("five_hour", 23.5, reset5h) + "," + window("seven_day", 41.2, reset7d) + "}")

// ingest runs Ingest in this process.
func ingest(t *testing.T, input, then string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errs strings.Builder
	code = Ingest(strings.NewReader(input), &out, &errs, then)
	if strings.Contains(errs.String(), private) {
		t.Errorf("stderr shows the document: %q", errs.String())
	}
	return out.String(), errs.String(), code
}

func stored(t *testing.T, now time.Time) store.View {
	t.Helper()
	st, err := store.Open(t.Context(), database())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	view, err := st.Latest(t.Context(), providerID, now)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

// windows describes the stored quotas, such as "5h=23.5".
func windows(view store.View) string {
	var all []string
	for _, q := range view.Quotas {
		used := "unknown"
		if q.UsedPercent != nil {
			used = fmt.Sprint(*q.UsedPercent)
		}
		all = append(all, q.Window+"="+used)
	}
	return strings.Join(all, " ")
}

func TestSavesTheLimits(t *testing.T) {
	isolate(t)
	stdout, stderr, code := ingest(t, both, "")
	if stdout != "" || stderr != "" || code != 0 {
		t.Fatalf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	view := stored(t, time.Now())
	if got := windows(view); got != "5h=23.5 7d=41.2" {
		t.Errorf("windows %q", got)
	}
	if got := view.Quotas[0].ResetsAt.Unix(); got != reset5h {
		t.Errorf("reset %d", got)
	}
	if view.Subscription == nil || view.Subscription.State != provider.SubActive {
		t.Errorf("subscription %+v", view.Subscription)
	}
	if len(view.Reads) != 2 || view.Reads[0].Source != "5h limit" || view.Reads[1].Source != "7d limit" {
		t.Errorf("reads %+v", view.Reads)
	}

	files, err := filepath.Glob(database() + "*")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("PRIVATE")) {
			t.Errorf("%s holds the document", filepath.Base(name))
		}
	}
}

func TestWhatIsNotThereIsNotSaved(t *testing.T) {
	five := window("five_hour", 10, reset5h)
	for name, c := range map[string]struct{ limits, want string }{
		"no rate_limits":       {"", ""},
		"a single window":      {`,"rate_limits":{` + five + "}", "5h=10"},
		"only the other":       {`,"rate_limits":{` + window("seven_day", 0, reset7d) + "}", "7d=0"},
		"already reset":        {`,"rate_limits":{` + window("five_hour", 10, 1_000_000_000) + "}", ""},
		"spend limit":          {`,"rate_limits":{` + window("spend_limit", 10, reset5h) + "}", ""},
		"over 100":             {`,"rate_limits":{` + window("five_hour", 120, reset5h) + "}", "5h=120"},
		"negative":             {`,"rate_limits":{` + window("five_hour", -1, reset5h) + "}", ""},
		"absurd":               {`,"rate_limits":{` + window("five_hour", 1e9, reset5h) + "}", ""},
		"reset in ms":          {`,"rate_limits":{` + window("five_hour", 1, reset5h*1000) + "}", ""},
		"no percentage":        {`,"rate_limits":{"five_hour":{"resets_at":4000000000}}`, ""},
		"no reset":             {`,"rate_limits":{"five_hour":{"used_percentage":1}}`, ""},
		"null window":          {`,"rate_limits":{"five_hour":null}`, ""},
		"one of the two is ok": {`,"rate_limits":{"five_hour":{"used_percentage":"a"},` + window("seven_day", 3, reset7d) + "}", "7d=3"},
	} {
		t.Run(name, func(t *testing.T) {
			isolate(t)
			_, stderr, code := ingest(t, document(c.limits), "")
			if stderr != "" || code != 0 {
				t.Fatalf("code %d, stderr %q", code, stderr)
			}
			if got := windows(stored(t, time.Now())); got != c.want {
				t.Errorf("windows %q, want %q", got, c.want)
			}
		})
	}
}

func TestWithoutASessionNothingIsSaved(t *testing.T) {
	isolate(t)
	_, stderr, _ := ingest(t, `{"rate_limits":{`+window("five_hour", 1, reset5h)+"}}", "")
	if _, err := os.Stat(database()); stderr != "" || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stderr %q, %v", stderr, err)
	}
}

func TestTheSameDocumentTwice(t *testing.T) {
	isolate(t)
	ingest(t, both, "")
	first := stored(t, time.Now()).Quotas[0].ObservedAt
	time.Sleep(5 * time.Millisecond)
	ingest(t, both, "")
	if got := stored(t, time.Now()).Quotas[0].ObservedAt; !got.Equal(first) {
		t.Errorf("observed at %v, then %v", first, got)
	}
}

func TestClaudeOffSavesNothingButRunsTheCommand(t *testing.T) {
	isolate(t)
	writeConfig(t, "[providers.deepseek]\n")
	stdout, stderr, code := ingest(t, both, "cat")
	if stdout != both || stderr != "" || code != 0 {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if _, err := os.Stat(database()); !errors.Is(err, os.ErrNotExist) {
		t.Error("a database was made", err)
	}
}

func TestTheCommandBehavesAsBefore(t *testing.T) {
	// Spaces, no final new line and bytes that are not UTF-8.
	odd := "  {\"a\": 1}\x00\xff\r\n\n  "
	dir := isolate(t)
	t.Chdir(dir)
	t.Setenv("MADEUP_VARIABLE", "made up")
	for _, c := range []struct {
		name, input, then, stdout, stderr string
		code                              int
	}{
		{"input", both, "cat", both, "", 0},
		{"odd input", odd, "cat", odd, "burntop: limits not saved: the input of the status line is not the expected JSON\n", 0},
		{"large input", both + strings.Repeat(" ", 1<<20), "wc -c | tr -d ' '", strconv.Itoa(len(both)+1<<20) + "\n", "", 0},
		{"input not read", both + strings.Repeat(" ", 1<<20), "echo hi", "hi\n", "", 0},
		{"both streams", both, "echo out; echo err >&2", "out\n", "err\n", 0},
		{"failure", both, "printf partial; exit 3", "partial", "", 3},
		{"not found", both, "exec /madeup/program 2>/dev/null", "", "", 127},
		{"killed", both, "kill -9 $$", "", "", 128 + 9},
		{"terminated", both, "kill -TERM $$", "", "", 128 + 15},
		{"quotes", both, `printf '%s|' "a 'b'" 'c "d"' "$MADEUP_VARIABLE"` + "\npwd", "a 'b'|c \"d\"|made up|" + dir + "\n", "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			stdout, stderr, code := ingest(t, c.input, c.then)
			if stdout != c.stdout || stderr != c.stderr || code != c.code {
				t.Errorf("code %d, stdout %.200q, stderr %q", code, stdout, stderr)
			}
		})
	}
}

// process is "ingest" started as a process of its own.
func process(t *testing.T, input, then string) (cmd *exec.Cmd, stdout, stderr *bytes.Buffer) {
	t.Helper()
	cmd = exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), asIngest+"="+then)
	cmd.Stdin = strings.NewReader(input)
	stdout, stderr = new(bytes.Buffer), new(bytes.Buffer)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd, stdout, stderr
}

// Whatever goes wrong with saving, the command is not affected, and nothing
// waits for more than a second.
func TestProblemsDoNotBreakTheStatusLine(t *testing.T) {
	// The limit of saving, with room for a slow machine. The busy timeout of
	// the store is five times the limit.
	const inTime = 4 * time.Second
	lock := func(t *testing.T) {
		ingest(t, document(""), "")
		db, err := sql.Open("sqlite", database())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		db.SetMaxOpenConns(1)
		if _, err := db.Exec("BEGIN EXCLUSIVE"); err != nil {
			t.Fatal(err)
		}
	}
	unusable := func(t *testing.T) {
		if err := os.MkdirAll(filepath.Dir(database()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(database(), []byte("this is not a database, only some text"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name  string
		setUp func(t *testing.T)
		input string
		want  string // in the line on stderr
	}{
		{"locked database", lock, both, "limits not saved"},
		{"unusable database", unusable, both, "usage.db"},
		{"broken configuration", func(t *testing.T) { writeConfig(t, "madeup = 1\n") }, both, "line 1: unknown setting"},
		{"relative data directory", func(t *testing.T) { t.Setenv("XDG_DATA_HOME", "madeup") }, both, "XDG_DATA_HOME"},
		{"invalid JSON", func(*testing.T) {}, "{" + private, "not the expected JSON"},
		{"empty input", func(*testing.T) {}, "", "not the expected JSON"},
		{"text for a number", func(*testing.T) {}, `{"cost":{"total_api_duration_ms":"` + private + `"}}`, "not the expected JSON"},
	} {
		for _, then := range []string{"cat; exit 7", ""} {
			t.Run(c.name+" "+then, func(t *testing.T) {
				isolate(t)
				c.setUp(t)
				cmd, stdout, stderr := process(t, c.input, then)
				start := time.Now()
				err := cmd.Run()
				if took := time.Since(start); took > inTime {
					t.Errorf("took %v", took)
				}
				wantOut, wantCode := "", 0
				if then != "" {
					wantOut, wantCode = c.input, 7
				}
				if code := cmd.ProcessState.ExitCode(); code != wantCode || stdout.String() != wantOut {
					t.Errorf("code %d, stdout %q, %v", code, stdout, err)
				}
				line := stderr.String()
				if !strings.HasPrefix(line, "burntop: ") || strings.Count(line, "\n") != 1 || !strings.Contains(line, c.want) ||
					strings.Contains(line, "PRIVATE") {
					t.Errorf("stderr %q, want %q", line, c.want)
				}
			})
		}
	}
}

func TestASlowCommandStillSaves(t *testing.T) {
	isolate(t)
	stdout, stderr, code := ingest(t, both, "sleep 1.5; echo done")
	if stdout != "done\n" || stderr != "" || code != 0 {
		t.Errorf("code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if got := windows(stored(t, time.Now())); got != "5h=23.5 7d=41.2" {
		t.Errorf("windows %q", got)
	}
}

func TestAPanicIsAnError(t *testing.T) {
	err := guard(func() error { panic(private) })
	if err == nil || strings.Contains(err.Error(), "PRIVATE") {
		t.Errorf("got %v", err)
	}
}

// running tells whether the process exists and has not ended.
func running(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	_, after, _ := strings.Cut(string(data), ") ")
	return !strings.HasPrefix(after, "Z")
}

func TestASignalStopsTheCommandToo(t *testing.T) {
	for name, c := range map[string]struct {
		sig        syscall.Signal
		group      bool // sent to the whole process group
		then, wait string
	}{
		"terminated":            {syscall.SIGTERM, false, "", "exec sleep 30"},
		"interrupted":           {syscall.SIGINT, false, "", "exec sleep 30"},
		"hung up":               {syscall.SIGHUP, false, "", "exec sleep 30"},
		"the command cleans up": {syscall.SIGTERM, false, "trap 'echo > cleaned; exit' TERM; ", "while :; do sleep 0.05; done"},
		"the command resists":   {syscall.SIGTERM, false, "trap '' TERM; ", "exec sleep 30"},
		"the group is stopped":  {syscall.SIGTERM, true, "", "sleep 30; true"},
		"the group is killed":   {syscall.SIGKILL, true, "", "sleep 30; true"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := isolate(t)
			file := filepath.Join(dir, "pids")
			cmd, _, stderr := process(t, both, c.then+"echo $$ > "+file+".tmp && mv "+file+".tmp "+file+"; "+c.wait)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Dir = dir
			// Files, so that a process left behind does not hold up Wait.
			cmd.Stdout, cmd.Stderr = nil, nil
			cmd.WaitDelay = time.Second
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()

			var pid int
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if data, err := os.ReadFile(file); err == nil {
					if _, err := fmt.Sscan(string(data), &pid); err != nil {
						t.Fatal(err)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the command did not start", stderr)
				}
			}
			to := cmd.Process.Pid
			if c.group {
				to = -to
			}
			sent := time.Now()
			if err := syscall.Kill(to, c.sig); err != nil {
				t.Fatal(err)
			}
			wantCode := 128 + int(c.sig)
			if c.sig == syscall.SIGKILL {
				wantCode = -1 // it has no say in it
			}
			var exit *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != wantCode {
				t.Errorf("ended with %v", err)
			}
			// Half a second, with room for a slow machine.
			if took := time.Since(sent); took > 4*time.Second {
				t.Errorf("took %v to end", took)
			}
			if strings.Contains(c.then, "cleaned") {
				if _, err := os.Stat(filepath.Join(dir, "cleaned")); err != nil {
					t.Error("the command did not get the signal:", err)
				}
			}
			for deadline := time.Now().Add(5 * time.Second); running(pid); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Errorf("process %d is still running", pid)
					syscall.Kill(pid, syscall.SIGKILL)
					break
				}
			}
		})
	}
}

package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// With this variable, the test binary only calls RunUsage, to test what only a
// real process shows.
const asUsage = "BURNTOP_TEST_USAGE"

// fake makes a shell script named claude the only program in PATH, so that the
// real one can never run: only builtins work without a full path. It returns a
// directory where the script can write, as $REC, and the one for temporary
// files. An empty script means that there is no claude.
func fake(t *testing.T, script string) (rec, tmp string) {
	t.Helper()
	isolate(t)
	bin, rec, tmp := t.TempDir(), t.TempDir(), t.TempDir()
	if script != "" {
		if !strings.HasPrefix(script, "#!") {
			script = "#!/bin/sh\nREC='" + rec + "'\n" + script
		}
		if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("TMPDIR", tmp)
	return rec, tmp
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func empty(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("%s is not empty: %v %v", dir, entries, err)
	}
}

// gone waits for the process whose number is in the file to end.
func gone(t *testing.T, file string) {
	t.Helper()
	var pid int
	if _, err := fmt.Sscan(read(t, file), &pid); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); running(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Errorf("process %d is still running", pid)
			syscall.Kill(pid, syscall.SIGKILL)
			return
		}
	}
}

func TestRunUsageRunsClaudeSo(t *testing.T) {
	rec, tmp := fake(t, `printf '[%s]\n' "$@" > "$REC/args"
/bin/cat /proc/$$/environ > "$REC/env"
pwd -P > "$REC/dir"
/bin/ls -A > "$REC/files"
/bin/cat > "$REC/stdin"
echo PRIVATE-stderr >&2
printf made-up-output`)
	t.Setenv("ANTHROPIC_API_KEY", "made-up-api-key")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "made-up-token")
	t.Setenv("ANTHROPIC_BASE_URL", "https://made-up.example")
	t.Setenv("DEEPSEEK_API_KEY", "made-up-key")
	t.Setenv("MADEUP_HOME", "made up")
	t.Setenv("https_proxy", "http://made-up.example")
	t.Setenv("LC_ALL", "C")

	out, err := RunUsage(t.Context())
	if err != nil || string(out) != "made-up-output" {
		t.Fatalf("out %q, %v", out, err)
	}
	want := "[-p]\n[/usage]\n[--safe-mode]\n[--no-session-persistence]\n[--output-format]\n[json]\n" +
		"[--model]\n[haiku]\n[--max-turns]\n[1]\n[--tools]\n[]\n"
	if got := read(t, filepath.Join(rec, "args")); got != want {
		t.Errorf("arguments:\n%s", got)
	}

	dir := strings.TrimSpace(read(t, filepath.Join(rec, "dir")))
	if real, _ := filepath.EvalSymlinks(filepath.Dir(database())); dir != filepath.Join(real, "claude") {
		t.Errorf("ran in %s, not in %s", dir, real)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("%v, %v", info, err)
	}
	if files := read(t, filepath.Join(rec, "files")); files != "" {
		t.Errorf("the directory had %q", files)
	}
	empty(t, tmp)
	if stdin := read(t, filepath.Join(rec, "stdin")); stdin != "" {
		t.Errorf("stdin %q", stdin)
	}

	got := strings.Split(strings.TrimSuffix(read(t, filepath.Join(rec, "env")), "\x00"), "\x00")
	for _, name := range []string{"HOME", "PATH", "TMPDIR", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "https_proxy", "LC_ALL"} {
		if !slices.Contains(got, name+"="+os.Getenv(name)) {
			t.Errorf("%s is missing", name)
		}
	}
	for _, v := range got {
		name, value, _ := strings.Cut(v, "=")
		if name == "PWD" && filepath.Base(value) != "claude" {
			t.Errorf("%s, but ran in %s", v, dir)
		}
		if name == "REC" || name == "CLAUDECODE" || strings.Contains(name, "MADEUP") || strings.Contains(name, "ANTHROPIC") || strings.Contains(name, "KEY") {
			t.Errorf("%s was passed on", name)
		}
	}
}

func TestRunUsageFailures(t *testing.T) {
	for _, c := range []struct{ name, script, out, err string }{
		{"missing", "", "", "claude was not found in PATH"},
		{"cannot run", "#!/madeup/interpreter\n", "", "claude cannot be run"},
		{"exit status", "printf partial; echo PRIVATE >&2; exit 3", "partial", "Claude Code failed: exit status 3"},
		{"killed", "kill -9 $$", "", "Claude Code was stopped by a signal"},
		{"huge", "/usr/bin/head -c 2000000 /dev/zero", "", "Claude Code printed too much"},
		{"empty", "exit 0", "", ""},
		{"just under the limit", "/usr/bin/head -c 1048576 /dev/zero", strings.Repeat("\x00", 1<<20), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, tmp := fake(t, c.script)
			out, err := RunUsage(t.Context())
			message := ""
			if err != nil {
				message = err.Error()
			}
			if string(out) != c.out || message != c.err {
				t.Errorf("out %.50q, error %q", out, message)
			}
			empty(t, tmp)
		})
	}
}

// A child that keeps the output open must not make us wait. It is stopped with
// Claude Code, but not if Claude Code ended by itself.
func TestRunUsageStopsOnlyWhatItMust(t *testing.T) {
	const child = `/bin/sleep 30 & echo $! > "$REC/child"` + "\n"
	bystander := exec.Command("/bin/sleep", "30")
	if err := bystander.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bystander.Process.Kill(); bystander.Wait() })

	for _, c := range []struct {
		name, script, out, err string
		timeout                time.Duration
	}{
		{"timeout", child + `echo $$ > "$REC/self"; /bin/sleep 30`, "", "Claude Code did not answer in time", time.Second},
		{"claude ends first", child + `echo $$ > "$REC/self"; printf answer`, "answer", "", time.Minute},
		{"child without the pipe", `/bin/sleep 30 >/dev/null & echo $! > "$REC/child"; echo $$ > "$REC/self"; printf answer`, "answer", "", time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec, tmp := fake(t, c.script)
			ctx, cancel := context.WithTimeout(t.Context(), c.timeout)
			defer cancel()
			start := time.Now()
			out, err := RunUsage(ctx)
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %v", took)
			}
			message := ""
			if err != nil {
				message = err.Error()
			}
			if string(out) != c.out || message != c.err {
				t.Errorf("out %q, error %q", out, message)
			}
			gone(t, filepath.Join(rec, "self"))
			if c.name == "timeout" {
				gone(t, filepath.Join(rec, "child"))
			} else {
				var child int
				if _, err := fmt.Sscan(read(t, filepath.Join(rec, "child")), &child); err != nil {
					t.Fatal(err)
				}
				if !running(child) {
					t.Error("what Claude Code left running was stopped")
				}
				syscall.Kill(child, syscall.SIGKILL)
			}
			empty(t, tmp)
			if !running(bystander.Process.Pid) {
				t.Error("a process that is not ours was stopped")
			}
		})
	}
}

func TestASignalStopsClaudeToo(t *testing.T) {
	const script = `/bin/sleep 30 & echo $! > "$REC/child"; echo $$ > "$REC/self"; : > "$REC/ready"; /bin/sleep 30`
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT} {
		t.Run(sig.String(), func(t *testing.T) {
			if signal.Ignored(sig) {
				t.Skip("ignored where the tests run")
			}
			rec, tmp := fake(t, script)
			cmd := exec.Command(os.Args[0])
			cmd.Env = append(os.Environ(), asUsage+"=1")
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if _, err := os.Stat(filepath.Join(rec, "ready")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("claude did not start")
				}
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			err := cmd.Wait()
			// Go ends in its own way for the last one.
			if sig != syscall.SIGQUIT {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatalf("ended with %v", err)
				}
				if status := exit.Sys().(syscall.WaitStatus); !status.Signaled() || status.Signal() != sig {
					t.Errorf("ended with %v", exit)
				}
			}
			gone(t, filepath.Join(rec, "child"))
			gone(t, filepath.Join(rec, "self"))
			empty(t, tmp)
		})
	}
}

// Under nohup the hang up is ignored, and must stay so. A broken pipe is no
// reason to stop, wherever it is.
func TestSomeSignalsDoNotStopClaude(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGPIPE} {
		t.Run(sig.String(), func(t *testing.T) { goesOn(t, sig) })
	}
}

func goesOn(t *testing.T, sig syscall.Signal) {
	rec, _ := fake(t, `: > "$REC/ready"; /bin/sleep 1; printf done`)
	cmd := exec.Command("/bin/sh", "-c", `trap '' HUP; exec "$0"`, os.Args[0])
	cmd.Env = append(os.Environ(), asUsage+"=1")
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(rec, "ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("claude did not start")
		}
	}
	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil || out.String() != "done" {
		t.Errorf("out %q, %v", out.String(), err)
	}
}

// Made-up lines, as /usage prints them.
const (
	intro       = "You are currently using your subscription to power your Claude Code usage\n\n"
	sessionLine = "Current session: 12% used · 40m of 5h · resets Jan 5, 6:50pm (Europe/Rome)\n"
	weekLine    = "Current week (all models): 34% used · day 3 of 7 · resets Jan 8, 3am (Europe/Rome)\n"
	rest        = "\nWhat's contributing to your usage?\n  Top subagents: " + private + " 7%\n"
)

var usageNow = time.Date(2026, 1, 5, 15, 0, 0, 0, time.UTC)

func answer(result string) string {
	data, _ := json.Marshal(map[string]any{
		"type": "result", "is_error": false, "total_cost_usd": 0, "result": result, "session_id": private,
	})
	return string(data)
}

// found describes the limits of the reads, such as "5h=12@2026-01-05T17:50".
func found(reads []provider.Read) string {
	var all []string
	for _, r := range reads {
		for _, q := range r.Quotas {
			all = append(all, fmt.Sprintf("%s=%v@%s", q.Window, *q.UsedPercent, q.ResetsAt.Format("2006-01-02T15:04")))
		}
	}
	return strings.Join(all, " ")
}

func TestParseUsage(t *testing.T) {
	const (
		five    = "5h=12@2026-01-05T17:50"
		seven   = "7d=34@2026-01-08T02:00"
		missing = "the limits are not in the answer"
		odd     = "unexpected answer"
		unknown = "unexpected answer, which does not tell its cost"
	)
	session := func(reset string) string {
		return "Current session: 12% used · 40m of 5h · resets " + reset + "\n"
	}
	week := func(reset string) string {
		return "Current week (all models): 34% used · day 3 of 7 · resets " + reset + "\n"
	}
	at := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, time.UTC)
	}
	used := func(percent string) string {
		return strings.Replace(sessionLine, "12%", percent, 1)
	}
	for _, c := range []struct {
		name, out string
		now       time.Time // usageNow if zero
		limits    string
		problem   string
	}{
		{name: "both", out: answer(intro + sessionLine + weekLine + rest), limits: five + " " + seven},
		{name: "only the session", out: answer(intro + sessionLine + rest), limits: five},
		{name: "only the week", out: answer(intro + weekLine), limits: seven},
		{name: "other weekly lines", out: answer(weekLine + "Current week (Opus): 90% used · day 3 of 7 · resets Jan 8, 3am (Europe/Rome)\n"), limits: seven},
		{name: "changed wording", out: answer("Current session: 12% used, resets Jan 5, 6:50pm (Europe/Rome)\n" + weekLine), limits: seven},
		{name: "nothing known", out: answer("Session 12% · " + private), problem: missing},
		{name: "not at the start", out: answer("  " + sessionLine + "x " + weekLine), problem: missing},
		{name: "more after the line", out: answer(strings.Replace(sessionLine, "\n", " or so\n", 1)), problem: missing},
		{name: "twice", out: answer(sessionLine + sessionLine + weekLine), limits: seven},
		{name: "zero", out: answer(used("0%")), limits: "5h=0@2026-01-05T17:50"},
		{name: "over 100", out: answer(used("150%")), limits: "5h=150@2026-01-05T17:50"},
		{name: "absurd percentage", out: answer(used("100001%")), problem: missing},
		{name: "negative", out: answer(used("-1%")), problem: missing},
		{name: "not a whole number", out: answer(used("1.5%")), problem: missing},

		{name: "no minutes", out: answer(session("Jan 5, 7pm (Europe/Rome)")), limits: "5h=12@2026-01-05T18:00"},
		{name: "midnight", out: answer(week("Jan 9, 12am (UTC)")), limits: "7d=34@2026-01-09T00:00"},
		{name: "noon", out: answer(week("Jan 9, 12pm (UTC)")), limits: "7d=34@2026-01-09T12:00"},
		{name: "New York", out: answer(session("Jan 5, 1:15pm (America/New_York)")), limits: "5h=12@2026-01-05T18:15"},
		{name: "Kolkata", out: answer(session("Jan 5, 11pm (Asia/Kolkata)")), limits: "5h=12@2026-01-05T17:30"},
		{name: "three parts", out: answer(session("Jan 5, 2pm (America/Argentina/Buenos_Aires)")), limits: "5h=12@2026-01-05T17:00"},
		{name: "unknown zone", out: answer(session("Jan 5, 6pm (Mars/Olympus)")), problem: missing},
		{name: "zone outside the database", out: answer(session("Jan 5, 6pm (../../etc/passwd)")), problem: missing},

		{name: "past", out: answer(session("Jan 5, 3pm (Europe/Rome)")), problem: missing},
		{name: "now", out: answer(session("Jan 5, 4pm (Europe/Rome)")), problem: missing},
		{name: "rounding after the window", out: answer(session("Jan 5, 9:03pm (Europe/Rome)")), limits: "5h=12@2026-01-05T20:03"},
		{name: "too far for the session", out: answer(session("Jan 5, 9:06pm (Europe/Rome)")), problem: missing},
		{name: "too far for the week", out: answer(week("Jan 13, 3am (Europe/Rome)")), problem: missing},
		{name: "no such day", out: answer(week("Feb 30, 3am (UTC)")), now: at(2, 27, 0, 0), problem: missing},
		{name: "no such hour", out: answer(week("Jan 8, 13pm (UTC)")), problem: missing},
		{name: "no leap year", out: answer(week("Feb 29, 3am (UTC)")), now: at(2, 27, 0, 0), problem: missing},

		{name: "next year", out: answer(session("Jan 1, 2am (Europe/Rome)") + week("Jan 6, 3am (Europe/Rome)")),
			now: at(12, 31, 22, 0), limits: "5h=12@2027-01-01T01:00 7d=34@2027-01-06T02:00"},
		{name: "next year, written", out: answer(session("Jan 1, 2027, 2am (Europe/Rome)") + week("Jan 6, 2027, 3:30am (Europe/Rome)")),
			now: at(12, 31, 22, 0), limits: "5h=12@2027-01-01T01:00 7d=34@2027-01-06T02:30"},
		{name: "another year, written", out: answer(session("Jan 1, 2026, 2am (Europe/Rome)")), now: at(12, 31, 22, 0), problem: missing},
		{name: "this year on its last day", out: answer(session("Dec 31, 11:30pm (UTC)")),
			now: at(12, 31, 22, 0), limits: "5h=12@2026-12-31T23:30"},
		{name: "already next year there", out: answer(session("Jan 1, 9am (Asia/Tokyo)")),
			now: at(12, 31, 22, 0), limits: "5h=12@2027-01-01T00:00"},
		{name: "clocks go forward", out: answer(week("Mar 30, 3am (Europe/Rome)")),
			now: at(3, 28, 12, 0), limits: "7d=34@2026-03-30T01:00"},
		{name: "clocks go back", out: answer(week("Oct 26, 3am (Europe/Rome)")),
			now: at(10, 24, 12, 0), limits: "7d=34@2026-10-26T02:00"},

		{name: "last known", out: answer("Showing last-known usage\n" + sessionLine + weekLine),
			problem: "Claude Code could not get the current limits"},
		{name: "is_error", out: `{"is_error":true,"total_cost_usd":0,"result":"` + private + `"}`,
			problem: "Claude Code reported an error"},
		{name: "cost", out: `{"is_error":false,"total_cost_usd":0.0001,"result":"` + private + `"}`, problem: provider.ProblemCost},
		{name: "cost without a result", out: `{"is_error":true,"total_cost_usd":0.01,"subtype":"error_max_turns"}`, problem: provider.ProblemCost},
		{name: "cost beside an odd field", out: `{"is_error":"yes","total_cost_usd":0.01}`, problem: provider.ProblemCost},
		{name: "empty", out: "", problem: unknown},
		{name: "not JSON", out: private, problem: unknown},
		{name: "a list", out: "[" + answer(sessionLine) + "]", problem: unknown},
		{name: "more than one object", out: answer(sessionLine) + answer(sessionLine), problem: unknown},
		{name: "no cost", out: `{"is_error":false,"result":"x"}`, problem: unknown},
		{name: "no is_error", out: `{"total_cost_usd":0,"result":"x"}`, problem: odd},
		{name: "no result", out: `{"is_error":false,"total_cost_usd":0}`, problem: odd},
	} {
		t.Run(c.name, func(t *testing.T) {
			now := c.now
			if now.IsZero() {
				now = usageNow
			}
			reads, problem := parseUsage([]byte(c.out), nil, now)
			if found(reads) != c.limits || problem != c.problem {
				t.Errorf("limits %q, problem %q", found(reads), problem)
			}
			if text := fmt.Sprintf("%+v %s", reads, problem); strings.Contains(text, "PRIVATE") {
				t.Errorf("the answer is kept: %s", text)
			}
		})
	}
}

func TestAFailedRunSavesNoLimit(t *testing.T) {
	failed := errors.New("made-up failure")
	reads, problem := parseUsage([]byte(answer(sessionLine)), failed, usageNow)
	if len(reads) != 0 || problem != "made-up failure" {
		t.Errorf("reads %+v, problem %q", reads, problem)
	}
}

func TestWait(t *testing.T) {
	now := usageNow
	read := func(source string, ago time.Duration, problem string) store.ReadStatus {
		r := store.ReadStatus{Source: source, TriedAt: now.Add(-ago), Problem: problem}
		if problem == "" {
			r.OKAt = r.TriedAt
		}
		return r
	}
	const (
		inside = "this runs inside Claude Code, where the status line gives the limits"
		saved  = "the limits were saved less than 5 minutes ago"
		tried  = "it was asked less than 5 minutes ago"
		failed = "the last time gave no answer, so not again before "
		cost   = "the last time had a cost, so not again before "
		maybe  = "the last time may have had a cost, so not again before "
		day    = 24 * time.Hour
	)
	for _, c := range []struct {
		name   string
		reads  []store.ReadStatus
		inside bool
		want   string
	}{
		{name: "never read"},
		{name: "inside Claude Code", inside: true, want: inside},
		{name: "old values", reads: []store.ReadStatus{read("5h limit", 6*time.Minute, ""), read(provider.SourceUsage, 6*time.Minute, "")}},
		{name: "5h just saved", reads: []store.ReadStatus{read("5h limit", time.Minute, "")}, want: saved},
		{name: "7d just saved", reads: []store.ReadStatus{read("7d limit", 5*time.Minute, "")}, want: saved},
		{name: "just asked", reads: []store.ReadStatus{read(provider.SourceUsage, time.Minute, "")}, want: tried},
		{name: "just failed", reads: []store.ReadStatus{read(provider.SourceUsage, time.Minute, "made-up")}, want: failed + "5 Jan 15:59"},
		{name: "failed within the hour", reads: []store.ReadStatus{read(provider.SourceUsage, time.Hour, "made-up")}, want: failed + "5 Jan 15:00"},
		{name: "failed a while ago", reads: []store.ReadStatus{read(provider.SourceUsage, 61*time.Minute, "made-up")}},
		{name: "still running, or stopped", reads: []store.ReadStatus{read(provider.SourceUsage, 0, provider.ProblemUnfinished)}, want: failed + "5 Jan 16:00"},
		{name: "the clock went back", reads: []store.ReadStatus{read(provider.SourceUsage, -time.Minute, "")}, want: tried},
		{name: "claude was not there", reads: []store.ReadStatus{read(provider.SourceUsage, time.Minute, errNotFound.Error())}},
		{name: "claude could not start", reads: []store.ReadStatus{read(provider.SourceUsage, time.Minute, errCannotRun.Error())}},
		{name: "cost unknown", reads: []store.ReadStatus{read(provider.SourceUsage, 6*day, provider.ProblemCostUnknown)}, want: maybe + "6 Jan 15:00"},
		{name: "cost", reads: []store.ReadStatus{read(provider.SourceUsage, 6*day, provider.ProblemCost), read("5h limit", time.Minute, "")},
			want: cost + "6 Jan 15:00"},
		{name: "cost long ago", reads: []store.ReadStatus{read(provider.SourceUsage, 7*day+time.Second, provider.ProblemCost)}},
	} {
		if got := Wait(store.View{Reads: c.reads}, now, c.inside); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

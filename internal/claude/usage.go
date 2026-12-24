package claude

// The limits can also be asked for, with the /usage command of the user's own
// Claude Code. Its answer is text for people, which goes on to describe how the
// person works: only the two lines of the limits are read, and nothing of the
// text is ever kept or shown.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/RaulSeganfreddo/burntop/internal/provider"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

const (
	usageTimeout = 30 * time.Second
	// How long to wait for the output after Claude Code has ended, if
	// something it started keeps the pipe open.
	usageWaitDelay = time.Second
	maxUsageOutput = 1 << 20

	// Claude Code is not asked more often than this.
	usageEvery = 5 * time.Minute
	// Nor for this long after an attempt that gave nothing.
	failurePause = time.Hour
	// Nor for this long after it answered at a cost, or in a way that leaves
	// the cost unknown.
	costPause = 7 * 24 * time.Hour
	// A window ends no later than its length from now, give or take the
	// rounding of the text and the difference between two clocks.
	resetSlack = 5 * time.Minute

	costUnknown = "unexpected answer, which does not tell its cost"
)

// Claude Code was not even started: trying again is harmless.
var (
	errNotFound  = errors.New("claude was not found in PATH")
	errCannotRun = errors.New("claude cannot be run")
)

// The prompt follows -p and --tools comes last: it takes a list, so it would
// swallow a prompt after it.
//
// A name that Claude Code does not know goes to the model as a message: the
// cheapest one, one turn and no tools keep the cost of that low.
var usageArgs = []string{"-p", "/usage", "--safe-mode", "--no-session-persistence",
	"--output-format", "json", "--model", "haiku", "--max-turns", "1", "--tools", ""}

// Usage reads the limits by running Claude Code once.
type Usage struct {
	At time.Time // of the attempt
	// Run returns what Claude Code printed, also if it failed. Its errors are
	// shown and saved, so they are fixed texts.
	Run func(context.Context) ([]byte, error)
}

// ID implements provider.Provider.
func (u Usage) ID() string { return providerID }

// Started is the attempt as saved before Claude Code runs, so that it counts
// even if nothing else is saved.
func (u Usage) Started() provider.Read {
	return provider.Read{Source: provider.SourceUsage, At: u.At, Problem: provider.ProblemUnfinished}
}

// Collect implements provider.Provider. It returns the limits that were found
// and, last, how the attempt went.
func (u Usage) Collect(ctx context.Context) []provider.Read {
	out, err := u.Run(ctx)
	reads, problem := parseUsage(out, err, u.At)
	return append(reads, provider.Read{Source: provider.SourceUsage, At: u.At, Problem: problem})
}

// Wait tells why Claude Code is not to be asked now, or nothing if it is. view
// is what is stored about it, and inside tells that we run in Claude Code.
func Wait(view store.View, now time.Time, inside bool) string {
	// The status line gives the limits there, and a sandbox is to be respected.
	if inside {
		return "this runs inside Claude Code, where the status line gives the limits"
	}
	var saved, tried time.Time
	var problem string
	for _, r := range view.Reads {
		switch r.Source {
		case provider.SourceLimit5h, provider.SourceLimit7d:
			if r.OKAt.After(saved) {
				saved = r.OKAt
			}
		case provider.SourceUsage:
			tried, problem = r.TriedAt, r.Problem
		}
	}
	within := func(pause time.Duration, at time.Time) bool { return !at.IsZero() && now.Sub(at) <= pause }
	end := func(pause time.Duration) string {
		return ", so not again before " + tried.Add(pause).In(now.Location()).Format("2 Jan 15:04")
	}
	switch {
	case problem == provider.ProblemCost && within(costPause, tried):
		return "the last time had a cost" + end(costPause)
	case problem == costUnknown && within(costPause, tried):
		return "the last time may have had a cost" + end(costPause)
	case within(usageEvery, saved):
		return "the limits were saved less than 5 minutes ago"
	case problem == errNotFound.Error() || problem == errCannotRun.Error():
		return ""
	case problem == "" && within(usageEvery, tried):
		return "it was asked less than 5 minutes ago"
	case problem != "" && within(failurePause, tried):
		return "the last time gave no answer" + end(failurePause)
	}
	return ""
}

// parseUsage reads the answer of Claude Code. It returns the limits, or why
// there are none. runErr is how running it went.
func parseUsage(out []byte, runErr error, now time.Time) ([]provider.Read, string) {
	var answer struct {
		IsError *bool    `json:"is_error"`
		Cost    *float64 `json:"total_cost_usd"`
		Result  *string  `json:"result"`
	}
	jsonErr := json.Unmarshal(out, &answer)
	// First: a text that went to the model can also end in a failure.
	if answer.Cost != nil && *answer.Cost > 0 {
		return nil, provider.ProblemCost
	}
	switch {
	case runErr != nil:
		return nil, runErr.Error()
	case answer.Cost == nil:
		return nil, costUnknown
	case jsonErr != nil || answer.IsError == nil:
		return nil, "unexpected answer"
	case *answer.IsError:
		return nil, "Claude Code reported an error"
	case answer.Result == nil:
		return nil, "unexpected answer"
	// Old numbers must not look new.
	case strings.Contains(*answer.Result, "last-known"):
		return nil, "Claude Code could not get the current limits"
	}

	var reads []provider.Read
	for _, w := range usageWindows {
		quota, ok := w.parse(*answer.Result, now)
		if !ok {
			continue
		}
		reads = append(reads, provider.Read{
			Source:       w.source,
			At:           now,
			Subscription: &provider.Subscription{State: provider.SubActive},
			Quotas:       []provider.Quota{quota},
		})
	}
	if len(reads) == 0 {
		return nil, "the limits are not in the answer"
	}
	return reads, ""
}

// usageWindow is the line of one window.
type usageWindow struct {
	source, window string
	length         time.Duration
	line           *regexp.Regexp // percentage, day, year if any, hour and time zone
}

var usageWindows = []usageWindow{
	{provider.SourceLimit5h, "5h", 5 * time.Hour, usageLine(`Current session`, `[^·\n]+ of 5h`)},
	{provider.SourceLimit7d, "7d", 7 * 24 * time.Hour, usageLine(`Current week \(all models\)`, `day \d of 7`)},
}

func usageLine(name, elapsed string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^` + name + `: (\d{1,6})% used · ` + elapsed +
		` · resets ([A-Z][a-z]{2} \d{1,2})(?:, (\d{4}))?, (\d{1,2}(?::\d{2})?[ap]m) \(([A-Za-z0-9_+/-]+)\)$`)
}

// parse finds the line of the window in text. It returns false if there is not
// exactly one that makes sense, which leaves what was known about the window.
func (w usageWindow) parse(text string, now time.Time) (provider.Quota, bool) {
	lines := w.line.FindAllStringSubmatch(text, -1)
	if len(lines) != 1 {
		return provider.Quota{}, false
	}
	percent, day, writtenYear, hour, zoneName := lines[0][1], lines[0][2], lines[0][3], lines[0][4], lines[0][5]
	used, err := strconv.ParseFloat(percent, 64)
	if err != nil || used > maxPercent {
		return provider.Quota{}, false
	}
	zone, err := time.LoadLocation(zoneName)
	if err != nil {
		return provider.Quota{}, false
	}
	layout := "Jan 2, 3pm"
	if strings.Contains(hour, ":") {
		layout = "Jan 2, 3:04pm"
	}
	t, err := time.Parse(layout, day+", "+hour)
	if err != nil {
		return provider.Quota{}, false
	}
	// The year is usually not written: it is this one or the next, whichever
	// puts the reset inside the window.
	year := now.In(zone).Year()
	for _, y := range []int{year, year + 1} {
		if writtenYear != "" && writtenYear != strconv.Itoa(y) {
			continue
		}
		reset := time.Date(y, t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, zone)
		// February 29 of another year would become March 1.
		if reset.Day() == t.Day() && reset.After(now) && reset.Sub(now) <= w.length+resetSlack {
			return provider.Quota{Window: w.window, UsedPercent: &used, ResetsAt: reset.UTC()}, true
		}
	}
	return provider.Quota{}, false
}

// usageEnv is what Claude Code gets of our environment: what it needs to find
// its files and the network. The rest can hold API keys, or variables that send
// the request elsewhere than to the subscription.
var usageEnv = regexp.MustCompile(`^(HOME|PATH|USER|LOGNAME|SHELL|TERM|LANG|LC_[A-Z]+|TZ|TMPDIR|XDG_[A-Z_]+|` +
	`CLAUDE_CONFIG_DIR|(?i:https?_proxy|no_proxy|all_proxy)|NODE_EXTRA_CA_CERTS|SSL_CERT_FILE|SSL_CERT_DIR)=`)

// RunUsage runs the /usage command of the claude program in PATH and returns
// what it printed. It runs in an empty directory next to the database, so that
// no project is loaded. It is always the same one: Claude Code may remember
// where it was run.
func RunUsage(ctx context.Context) ([]byte, error) {
	program, err := exec.LookPath("claude")
	if err != nil {
		return nil, errNotFound
	}
	database, err := store.DefaultPath()
	if err != nil {
		return nil, errCannotRun
	}
	dir := filepath.Join(filepath.Dir(database), "claude")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errCannotRun
	}
	ctx, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()

	// Claude Code has a session of its own, so a signal to us does not reach
	// it: we stop it, and then end as we would have.
	signals := make(chan os.Signal, 1)
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		if !signal.Ignored(s) {
			signal.Notify(signals, s)
		}
	}
	// If nobody reads our output any more, printing would end us and leave
	// Claude Code alone. Asking for the signal, without using it, prevents that.
	broken := make(chan os.Signal, 1)
	signal.Notify(broken, syscall.SIGPIPE)
	defer signal.Stop(broken)
	out, stopped, err := runClaude(ctx, program, dir, signals)
	signal.Stop(signals)
	if stopped == nil {
		select {
		case stopped = <-signals:
		default:
		}
	}
	if stopped != nil {
		_ = syscall.Kill(os.Getpid(), stopped.(syscall.Signal))
		return nil, errors.New("stopped by a signal")
	}
	return out, err
}

// runClaude runs program in dir until it ends, ctx is done or a signal comes,
// which it returns. In the last two cases it stops all that was started. If
// Claude Code ends by itself, what it leaves running is its own affair.
func runClaude(ctx context.Context, program, dir string, signals <-chan os.Signal) ([]byte, os.Signal, error) {
	var out limited
	cmd := exec.Command(program, usageArgs...)
	cmd.Dir = dir
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool {
		return !usageEnv.MatchString(v)
	}), "PWD="+dir)
	cmd.Stdout = &out
	// Stdin and stderr are left unset, which connects them to the null device.
	// A new session cannot use our terminal, and is a process group that can be
	// stopped as a whole.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = usageWaitDelay
	if err := cmd.Start(); err != nil {
		return nil, nil, errCannotRun
	}
	// The group has only what Claude Code started. This is not for after the end:
	// its number could then belong to others.
	stop := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var stopped os.Signal
	timedOut := false
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		timedOut = true
		stop()
		err = <-done
	case stopped = <-signals:
		stop()
		err = <-done
	}

	var exit *exec.ExitError
	switch {
	case out.overflow:
		return nil, stopped, errors.New("Claude Code printed too much")
	case timedOut:
		err = errors.New("Claude Code did not answer in time")
	// It ended well, but something it started kept the pipe open.
	case errors.Is(err, exec.ErrWaitDelay):
		err = nil
	case errors.As(err, &exit) && exit.Exited():
		err = fmt.Errorf("Claude Code failed: exit status %d", exit.ExitCode())
	case errors.As(err, &exit):
		err = errors.New("Claude Code was stopped by a signal")
	case err != nil:
		err = errors.New("cannot read the answer of Claude Code")
	}
	return out.data, stopped, err
}

// limited keeps the output of a command, up to maxUsageOutput bytes.
type limited struct {
	data     []byte
	overflow bool
}

func (l *limited) Write(p []byte) (int, error) {
	if len(l.data)+len(p) > maxUsageOutput {
		l.overflow = true
		return 0, errors.New("too much output")
	}
	l.data = append(l.data, p...)
	return len(p), nil
}

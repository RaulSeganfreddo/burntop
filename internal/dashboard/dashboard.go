// Package dashboard is the interactive screen. It shows the state that package
// status gives, and knows nothing about the providers.
package dashboard

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/RaulSeganfreddo/burntop/internal/status"
)

// endWithin is more than it takes to stop everything.
const endWithin = 5 * time.Second

// Options is what the dashboard needs from outside.
type Options struct {
	// Load returns the saved state.
	Load func(context.Context) ([]status.Provider, error)
	// Refresh reads the providers again and saves what it finds. It is auto
	// if nobody asked for it just now. It returns what there is to tell the
	// user, such as why something was not asked.
	Refresh func(ctx context.Context, auto bool) (string, error)
	// NoColor keeps to bold and dim.
	NoColor bool
	// Theme names the colours, and NoBackground keeps those of the terminal
	// behind the text. Both can be changed with a key while it runs.
	Theme        string
	NoBackground bool
	// Input and Output replace the terminal in tests.
	Input  io.Reader
	Output io.Writer

	now     func() time.Time
	program []tea.ProgramOption
}

// keyboard is the terminal that we read. Bubble Tea would go on without it.
type keyboard struct {
	*os.File
	closed func()
}

func (k keyboard) Read(p []byte) (int, error) {
	n, err := k.File.Read(p)
	if err != nil {
		k.closed()
	}
	return n, err
}

// Run shows the dashboard until the user quits, the terminal is closed or a
// signal asks to end. When it returns, the terminal is as before and nothing is
// left running.
func Run(ctx context.Context, opts Options) error {
	// The signals stay caught until the end: stopping Claude Code, the refresh
	// sends the one that stopped it again, which must not end us halfway.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	// But not forever: if the terminal takes nothing more, the screen cannot
	// be left, and another signal must be able to end us.
	context.AfterFunc(ctx, func() { time.AfterFunc(endWithin, stop) })
	var jobs sync.WaitGroup
	// The screen is gone by then, so quitting is immediate for the user.
	defer jobs.Wait()
	defer cancel()

	if opts.Input == nil {
		opts.Input = os.Stdin
	}
	if f, ok := opts.Input.(*os.File); ok {
		opts.Input = keyboard{f, cancel}
	}
	programOpts := []tea.ProgramOption{tea.WithContext(ctx), tea.WithoutSignalHandler(), tea.WithInput(opts.Input)}
	if opts.Output != nil {
		programOpts = append(programOpts, tea.WithOutput(opts.Output))
	}
	m := newModel(ctx, opts, &jobs)
	_, err := tea.NewProgram(m, append(programOpts, opts.program...)...).Run()
	// Being asked to end is not a failure.
	if ctx.Err() != nil && !errors.Is(err, tea.ErrProgramPanic) {
		return nil
	}
	return err
}

// Command burntop shows how much is left on AI subscriptions and how much
// pay-as-you-go APIs are costing.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/RaulSeganfreddo/burntop/internal/claude"
	"github.com/RaulSeganfreddo/burntop/internal/collect"
	"github.com/RaulSeganfreddo/burntop/internal/config"
	"github.com/RaulSeganfreddo/burntop/internal/dashboard"
	"github.com/RaulSeganfreddo/burntop/internal/doctor"
	"github.com/RaulSeganfreddo/burntop/internal/status"
	"github.com/RaulSeganfreddo/burntop/internal/store"
)

const usage = `Usage: burntop [command]

Without a command it opens the dashboard.

Commands:
  collect  Read every provider that is on and save the values
  status [--json]
           Show the saved values, without reading them again
  doctor   Try every source and report the outcome, without keys or values
  setup claude
           Add burntop to the status line of Claude Code, after asking
  ingest claude-statusline [--then '<command>']
           Save the limits that Claude Code sends to the status line, then run
           the command. Claude Code runs this, not you
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	asJSON := slices.Equal(args, []string{"status", "--json"})
	switch {
	case asJSON:
		args = args[:1]
	case slices.Equal(args, []string{"setup", "claude"}):
		if err := claude.Setup(stdin, stdout, claude.SetupOptions{}); err != nil {
			fmt.Fprintf(stderr, "burntop: %v\n", err)
			return 1
		}
		return 0
	case slices.Equal(args, []string{"ingest", "claude-statusline"}):
		return claude.Ingest(stdin, stdout, stderr, "")
	case len(args) == 4 && slices.Equal(args[:3], []string{"ingest", "claude-statusline", "--then"}):
		return claude.Ingest(stdin, stdout, stderr, args[3])
	case len(args) == 0:
		if !isTerminal(stdin) || !isTerminal(stdout) {
			fmt.Fprintln(stderr, "burntop: the dashboard needs a terminal: use burntop status")
			return 2
		}
		if _, err := command(context.Background(), "", false, stdout); err != nil {
			fmt.Fprintf(stderr, "burntop: %v\n", err)
			return 1
		}
		return 0
	case len(args) != 1 || args[0] == "setup" || args[0] == "ingest":
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "collect", "status", "doctor":
		ok, err := command(context.Background(), args[0], asJSON, stdout)
		if err != nil {
			fmt.Fprintf(stderr, "burntop: %v\n", err)
		}
		if err != nil || !ok {
			return 1
		}
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "burntop: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func isTerminal(v any) bool {
	f, ok := v.(interface{ Fd() uintptr })
	return ok && term.IsTerminal(f.Fd())
}

// command runs a command that needs the configuration; without a name it is the
// dashboard. It returns false if a provider could not be read, which the command
// has already explained.
func command(ctx context.Context, name string, asJSON bool, stdout io.Writer) (bool, error) {
	path, err := config.DefaultPath()
	if err != nil {
		return false, err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	if name == "doctor" {
		return doctor.Run(ctx, stdout, cfg, doctor.Options{}), nil
	}

	path, err = store.DefaultPath()
	if err != nil {
		return false, err
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	defer st.Close()
	if name == "" {
		return true, showDashboard(ctx, cfg, st)
	}
	if name == "collect" {
		return collect.Run(ctx, stdout, cfg, st, collect.Options{})
	}
	now := time.Now()
	providers, err := status.Load(ctx, cfg, st, now)
	if err != nil {
		return false, err
	}
	if asJSON {
		return true, status.WriteJSON(stdout, providers, now)
	}
	return true, status.Write(stdout, providers, now)
}

// showDashboard shows the screen, which reads the store and refreshes it.
func showDashboard(ctx context.Context, cfg config.Config, st *store.Store) error {
	return dashboard.Run(ctx, dashboard.Options{
		Load: func(ctx context.Context) ([]status.Provider, error) {
			now := time.Now()
			providers, err := status.Load(ctx, cfg, st, now)
			if err != nil {
				return nil, err
			}
			return providers, status.LoadHistory(ctx, st, providers, now)
		},
		Refresh: func(ctx context.Context, auto bool) (string, error) {
			return refresh(ctx, cfg, st, collect.Options{Auto: auto, NoTerminal: true})
		},
		NoColor:      os.Getenv("NO_COLOR") != "",
		Theme:        cfg.Dashboard.Theme,
		NoBackground: !cfg.Dashboard.Background,
	})
}

// refresh collects without printing. It returns why Claude Code was not asked,
// if it was not.
func refresh(ctx context.Context, cfg config.Config, st *store.Store, opts collect.Options) (string, error) {
	var notAsked string
	opts.NotAsked = func(line string) { notAsked = line }
	_, err := collect.Run(ctx, io.Discard, cfg, st, opts)
	return notAsked, err
}
